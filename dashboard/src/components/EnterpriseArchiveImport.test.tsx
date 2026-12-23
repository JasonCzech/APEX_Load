// @vitest-environment jsdom

import { act, useState, type ReactNode } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError } from '../hooks/apiClient'
import EnterpriseArchiveImport from './EnterpriseArchiveImport'
import ImportRightRail from './ImportRightRail'
import {
  createImportReviewRailStore,
  ImportCoverageContext,
  ImportReviewRailHostContext,
  ImportReviewRailStoreContext,
  type ImportCoverageData,
} from './importRightRailState'
import { storedZipFixture } from '../test/zipFixture'
import { setCachedDslParameterCatalog } from './dslParameterCatalog'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'

function EnterpriseArchiveCoverageHarness({ children }: { children: ReactNode }) {
  const [coverage, setCoverage] = useState<ImportCoverageData | null>(null)
  const [activeTab, setActiveTab] = useState<'review' | 'help' | 'coverage'>('help')
  return (
    <ImportCoverageContext.Provider value={setCoverage}>
      <div className="scripts-import-layout">
        <div className="scripts-import-main">{children}</div>
        <ImportRightRail
          sourceKey="enterprise_archive"
          collapsed={false}
          onToggleCollapsed={vi.fn()}
          activeTab={activeTab}
          onSelectTab={setActiveTab}
          coverage={coverage}
        />
      </div>
    </ImportCoverageContext.Provider>
  )
}

setCachedDslParameterCatalog(FALLBACK_DSL_PARAMETER_CATALOG)

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  getEnterpriseArchiveSupportMatrix: vi.fn(),
  importEnterpriseArchive: vi.fn(),
  validateEnterpriseArchiveImport: vi.fn(),
  createScript: vi.fn(),
  // Keyed creates reach the createScript mock; intent tests assert the key.
  createScriptKeyed: vi.fn(async (...args: [script: unknown, projectId?: string, folderId?: string | null, key?: string]) => ({ kind: 'created' as const, resource: await apiMock.createScript(args[0], args[1], args[2]) })),
  saveEnterpriseArchiveImport: vi.fn(),
  deleteScript: vi.fn(),
  createAuthoringSession: vi.fn(),
  startDraftBrowserReplaySession: vi.fn(),
  getBrowserReplaySession: vi.fn(),
  applySecretBindings: vi.fn(),
  applyImportParameterization: vi.fn(),
  applyImportSharedValues: vi.fn(),
  getProjectSecretStatuses: vi.fn(),
  createProjectSecrets: vi.fn(),
  migrateImportSecrets: vi.fn(),
  discardImportSecretSession: vi.fn(),
  uploadJavaClasspathJar: vi.fn(),
}

vi.mock('../hooks/useApi', () => ({
  useApi: () => apiMock,
}))

// CodeMirror can't measure layout under jsdom; render the pane's text directly so
// the source/DSL content is assertable. The real editor is verified in-browser.
// Shared assets opens over the review; its own behaviour is SharedAssetsDialog's test.
vi.mock('./SharedAssetsDialog', () => ({
  default: ({ section, onClose }: { section: string; onClose: () => void }) => <button type="button" onClick={onClose}>{`Close Shared assets ${section}`}</button>,
}))
vi.mock('./LinkedCodePane', () => ({
  default: ({ value, ariaLabel }: { value: string; ariaLabel?: string }) => (
    <pre aria-label={ariaLabel}>{value}</pre>
  ),
}))

const sourceReviewFixture = {
  source_files: [
    {
      path: 'Action.c',
      language: 'c',
      content: 'Action()\n{\n\tweb_url("Homepage",\n\t\t"URL=https://example.com/app/home",\n\t\tLAST);\n}',
      original_bytes: 96,
      redacted: true,
    },
  ],
  mappings: [
    {
      id: 'action-homepage',
      source_file: 'Action.c',
      start_line: 3,
      end_line: 5,
      function: 'web_url',
      target_path: 'actions[0]',
      target_name: 'Homepage',
      target_kind: 'action',
      status: 'converted',
      notes: 'Converted to a generated APEX Load action.',
    },
  ],
}

function executableEnterpriseResult(script: Record<string, unknown>, extra: Record<string, unknown> = {}) {
  return {
    scripts: [script],
    script,
    warnings: [],
    unsupported_elements: [],
    assumptions: [],
    review_sections: [],
    repair_suggestions: [],
    summary: {
      project_file: 'Login.usr',
      unsupported_function_count: 0,
      migration_readiness: {
        score_pct: 100,
        blocked: false,
        summary: 'No migration blockers.',
        policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
      },
    },
    stats: {
      total_functions: 1,
      converted_actions: 1,
      extractors: 0,
      think_times: 0,
      transactions: 0,
      skipped: 0,
    },
    ...extra,
  }
}

type TLSRange = { min_version: string; max_version: string }

// A validated Web draft whose init step still sets SSL 2/3, as the converter
// gates it. `protected:<name>` is its server candidate; a selected TLS range
// clears the gate and is recorded in config.http.tls.
function legacyTLSDraft(name: string, token = `protected:${name}`, tls?: TLSRange) {
  return {
    name, version: '1.0.0', protocol: 'http',
    config: { base_url: 'https://example.test', ...(tls ? { http: { tls } } : {}) },
    init: [{
      name: 'Select_supported_TLS', type: 'source_review', target: '',
      metadata: tls
        ? { source_file: 'vuser_init.c', source_line: 3, migration_change: `Operator selected TLS ${tls.min_version}–${tls.max_version}; intentional migration, not exact LR parity.` }
        : { source_file: 'vuser_init.c', source_line: 3, execution_blocker: 'legacy_tls_replacement' },
    }],
    actions: [{ name: 'Home', type: 'request', method: 'GET', target: '/home' }],
    metadata: { import: { source: 'enterprise_script_archive', preserved: { server_import_attestation_v1: token } } },
  }
}

const repairedTLSToken = (name: string) => `protected:${name}:repaired`

// The guided-repair endpoints for legacyTLSDraft candidates. Inspect reports
// the TLS gate, a select_tls preview shows the change, and apply stores the
// repaired draft as the new candidate `protected:<name>:repaired`, which
// expires at repairedExpiresAt (given per draft name, or for every draft).
function stubTLSRepairEndpoints(repairedExpiresAt: string | ((name: string) => string) = '2099-09-19T00:00:00Z') {
  const fetchMock = vi.fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>(async (input, init) => {
    const url = String(input)
    if (!url.includes('/scripts/import/repairs/')) {
      return new Response(JSON.stringify({ error: 'not stubbed' }), { status: 404, headers: { 'content-type': 'application/json' } })
    }
    const body = JSON.parse(String(init?.body || '{}')) as { candidate_id: string; operation: { type: string; tls_min?: string; tls_max?: string } }
    const name = body.candidate_id.replace(/^protected:/, '').replace(/:repaired$/, '')
    const repairedCandidate = body.candidate_id.endsWith(':repaired')
    const applying = url.endsWith('/apply')
    const tls = { min_version: body.operation.tls_min || '1.2', max_version: body.operation.tls_max || '1.3' }
    const original = legacyTLSDraft(name)
    const pending = body.operation.type === 'inspect' && !repairedCandidate
    const candidate = applying || repairedCandidate ? repairedTLSToken(name) : body.candidate_id
    const script = pending ? original : legacyTLSDraft(name, candidate, tls)
    return new Response(JSON.stringify({
      candidate_id: candidate, revision: candidate, before: original, script,
      findings: pending ? [{ code: 'legacy_tls_replacement', action_path: 'init[0]', source_ref: 'vuser_init.c:3', gate: 'execution', detail: 'Choose a supported TLS replacement for legacy SSL; this is an intentional migration.' }] : [],
      readiness: { replay_ready: !pending, promotion_ready: !pending, blocking_codes: pending ? ['legacy_tls_replacement'] : [] },
      secret_binding_requirements: [],
      fidelity_report: { promotion_status: pending ? 'blocked' : 'promotable', blockers: [] },
      expires_at: applying || repairedCandidate ? (typeof repairedExpiresAt === 'function' ? repairedExpiresAt(name) : repairedExpiresAt) : '2099-09-19T00:00:00Z',
    }), { status: 200, headers: { 'content-type': 'application/json' } })
  })
  vi.stubGlobal('fetch', fetchMock)
  return {
    applies: () => fetchMock.mock.calls.filter(([url]) => String(url).endsWith('/scripts/import/repairs/apply')),
  }
}

// The converter's warning for one legacy TLS call. Its gate covers it.
const LEGACY_TLS_WARNING = 'web_set_sockets_option SSL_VERSION="2&3" is unsupported; APEX TLS defaults remain unchanged and review is required'
const ASSERTION_WARNING = 'line 9: web_reg_find Search=ALL checks the main response body only'

// A validated Web draft with two legacy TLS gates in init, each covering the
// converter's TLS warning; a value its producer sets too late (C_StoreId) and
// one nothing sets (c_promo). The repaired draft records the TLS choice and
// carries the preflight the server restamps after the repair.
function readinessDraft(name: string, token = `protected:${name}`, repaired = false) {
  const tlsGate = (line: number) => ({
    name: `web_set_sockets_option_${line}`, type: 'source_review', target: '',
    metadata: repaired
      ? { source_file: 'vuser_init.c', source_line: line, covered_warnings: [LEGACY_TLS_WARNING], migration_change: 'Operator selected TLS 1.2–1.3; intentional migration, not exact LR parity.' }
      : { source_file: 'vuser_init.c', source_line: line, covered_warnings: [LEGACY_TLS_WARNING], execution_blocker: 'legacy_tls_replacement', import_review: { reason_codes: ['legacy_tls_replacement'], resolution: 'select_tls', source: 'enterprise_script_archive', source_refs: [`vuser_init.c:${line}`] } },
  })
  const review = (code: string, line: number) => ({ source_file: 'Action.c', source_line: line, review_reasons: [code], review_gate: code, review_required: true, promotion_blocker: true })
  return {
    name, version: '1.0.0', protocol: 'http',
    config: { base_url: 'https://shop.example.test', ...(repaired ? { http: { tls: { min_version: '1.2', max_version: '1.3' } } } : {}) },
    init: [tlsGate(3), { name: 'login', type: 'GET', method: 'GET', target: '/login' }, tlsGate(5)],
    actions: [
      { name: 'store', type: 'GET', method: 'GET', target: '/stores/{{var.C_StoreId}}', metadata: review('conditional_producer:C_StoreId', 2) },
      { name: 'stores', type: 'GET', method: 'GET', target: '/stores', extractors: [{ name: 'C_StoreId', source: 'body', type: 'regex', expression: 'C_StoreId=(\\w+)' }] },
      { name: 'promo', type: 'GET', method: 'GET', target: '/promo/{{var.c_promo}}', metadata: review('missing_producer:c_promo', 6) },
    ],
    metadata: { import: { source: 'enterprise_script_archive', preserved: {
      server_import_attestation_v1: token,
      replay_preflight: {
        valid: repaired, action_count: 6, expected_action_count: 6, data_source_count: 0, parameter_count: 0,
        missing_variables: ['C_StoreId', 'c_promo'], placeholder_variables: ['C_StoreId', 'c_promo'], late_produced_variables: ['C_StoreId'],
        issues: repaired ? [] : [0, 2].map(index => `init[${index}] "web_set_sockets_option_${index + 3}": execution blocker legacy_tls_replacement blocks replay until the imported behavior is resolved`),
        warnings: [LEGACY_TLS_WARNING, ASSERTION_WARNING, 'variable(s) with no seed or preceding extractor are sent as placeholder text: C_StoreId, c_promo'],
        checks: [
          { id: 'validation', label: 'Script validation', status: 'warn' },
          { id: 'review_gates', label: 'Review gates', status: repaired ? 'pass' : 'fail' },
          { id: 'variables', label: 'Variable readiness', status: 'warn' },
        ],
      },
    } } },
  }
}

function readinessArchiveResult(script: Record<string, unknown>, extra: Record<string, unknown> = {}) {
  return executableEnterpriseResult(script, {
    warnings: [LEGACY_TLS_WARNING, LEGACY_TLS_WARNING, ASSERTION_WARNING],
    review_sections: [
      { key: 'warnings', title: 'Conversion Warnings', severity: 'warning', summary: 'Review converter warnings.', items: [LEGACY_TLS_WARNING, LEGACY_TLS_WARNING, ASSERTION_WARNING] },
      { key: 'runtime_settings_parity', title: 'Runtime settings parity', severity: 'warning', summary: 'One runtime setting differs.', items: ['Partial: Logging'] },
      { key: 'detected_protocol', title: 'Detected Source Protocol', severity: 'warning', summary: 'Web HTTP/HTML', items: ['Conflict: none'] },
      { key: 'preserved_metadata', title: 'Preserved Source Metadata', severity: 'info', summary: 'Kept.', items: ['Project file: Shop.usr'] },
    ],
    fidelity_report: { promotion_status: 'blocked', blockers: ['legacy_tls_replacement at init[0]', 'legacy_tls_replacement at init[2]'] },
    ...extra,
  })
}

// The guided-repair endpoints for readinessDraft candidates, answering as the
// server does: findings as FindingsFromScript reads the draft, and one
// select_tls apply clears both TLS gates. An inspection can fail or wait for
// release().
function stubReadinessRepairEndpoints({ inspect = 'answer' }: { inspect?: 'answer' | 'fail' | 'pending' } = {}) {
  let release: () => void = () => {}
  const held = new Promise<void>(resolve => { release = resolve })
  const fetchMock = vi.fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>(async (input, init) => {
    const url = String(input)
    const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
    if (!url.includes('/scripts/import/repairs/')) return json({ error: 'not stubbed' }, 404)
    const body = JSON.parse(String(init?.body || '{}')) as { candidate_id: string; operation: { type: string } }
    const applying = url.endsWith('/apply')
    const name = body.candidate_id.replace(/^protected:/, '').replace(/:repaired$/, '')
    const repairedCandidate = body.candidate_id.endsWith(':repaired')
    const repaired = applying || repairedCandidate || body.operation.type === 'select_tls'
    if (body.operation.type === 'inspect' && !repairedCandidate) {
      if (inspect === 'fail') return json({ error: 'Repair inspection is unavailable.' }, 500)
      if (inspect === 'pending') await held
    }
    const candidate = applying || repairedCandidate ? `protected:${name}:repaired` : body.candidate_id
    const tlsFindings = repaired ? [] : [[0, 3], [2, 5]].map(([index, line]) => ({
      code: 'legacy_tls_replacement', severity: 'blocker', element: `web_set_sockets_option_${line}`, detail: 'imported behavior has an unresolved execution blocker',
      location: `init[${index}]`, action_path: `init[${index}]`, source: 'enterprise_script_archive', reason_code: 'legacy_tls_replacement', source_ref: `vuser_init.c:${line}`, resolution: 'select_tls', gate: 'execution',
    }))
    const reviewFindings = [['conditional_producer:C_StoreId', 'actions[0]', 'store'], ['missing_producer:c_promo', 'actions[2]', 'promo']].map(([code, path, element]) => ({
      code, severity: 'warning', element, detail: 'imported behavior requires review before replay or promotion', location: path, action_path: path, gate: 'promotion', acknowledgement_required: true,
    }))
    const reviewCodes = ['conditional_producer:C_StoreId', 'missing_producer:c_promo']
    return json({
      candidate_id: candidate, revision: candidate, before: readinessDraft(name, body.candidate_id), script: readinessDraft(name, candidate, repaired),
      findings: [...tlsFindings, ...reviewFindings],
      readiness: { state: 'blocked', draft_valid: true, replay_ready: repaired, promotion_ready: false, blocking_codes: repaired ? [] : ['legacy_tls_replacement'], review_codes: reviewCodes },
      secret_binding_requirements: [],
      fidelity_report: { promotion_status: 'blocked', blockers: repaired ? [] : ['legacy_tls_replacement'], warnings: reviewCodes },
      expires_at: '2099-09-19T00:00:00Z',
    })
  })
  vi.stubGlobal('fetch', fetchMock)
  const operations = (type: string) => fetchMock.mock.calls.filter(([, init]) => JSON.parse(String(init?.body || '{}')).operation?.type === type)
  return { release: () => release(), inspections: () => operations('inspect'), applies: () => fetchMock.mock.calls.filter(([url]) => String(url).endsWith('/scripts/import/repairs/apply')) }
}

// Every import count for the selected draft, as the reader sees each one.
function importReadinessCounts(container: HTMLElement) {
  const tabs = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Script archive review sections"] [role="tab"]'))
  return {
    line: container.querySelector('.lr-tab-readiness')?.textContent,
    badges: Object.fromEntries(tabs.map(tab => [tab.id.replace('lr-validation-review-tab-', ''), tab.querySelector('.lr-tab-count')?.textContent || ''])),
    stepper: Array.from(container.querySelectorAll('.lr-import-step')).find(step => step.textContent?.includes('Review and resolve'))?.querySelector('small')?.textContent,
    categories: Array.from(container.querySelectorAll('.lr-issue-queue summary')).map(summary => summary.textContent),
  }
}

function attestationOf(script: { metadata?: { import?: { preserved?: Record<string, unknown> } } }) {
  return script.metadata?.import?.preserved?.server_import_attestation_v1
}

function cssRule(css: string, selector: string) {
  const selectorIndex = css.indexOf(`${selector} {`)
  expect(selectorIndex).toBeGreaterThanOrEqual(0)
  const bodyStart = css.indexOf('{', selectorIndex) + 1
  const bodyEnd = css.indexOf('}', bodyStart)
  return css.slice(bodyStart, bodyEnd)
}

describe('EnterpriseArchiveImport', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    setCachedDslParameterCatalog(FALLBACK_DSL_PARAMETER_CATALOG)
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)

    apiMock.getEnterpriseArchiveSupportMatrix.mockResolvedValue({
      support_matrix: [
        {
          id: 'http_transport',
          area: 'HTTP',
          concept: 'Timeouts, redirects, and connection reuse',
          status: 'executed',
        },
        {
          id: 'logging',
          area: 'Logging',
          concept: 'Log level, error-only, and extended logging options',
          status: 'partial',
        },
        {
          id: 'streaming',
          area: 'Streaming',
          concept: 'Adaptive or fixed playback settings',
          status: 'executed',
        },
      ],
      notes: ['Streaming settings execute in the HTTP runtime for media-like responses.'],
      tested_examples: [
        {
          title: 'Extended Web HTTP/HTML runtime import',
          coverage: 'Parses transport, pacing, logging, browser emulation, and DFE settings into APEX Load config.',
          test: 'pkg/convert/enterprisearchive/converter_test.go::TestParseRuntimeCfgToScriptConfigMapsExtendedRuntimeSettings',
        },
      ],
      protocol_support_matrix: [
        {
          id: 'web_http_html',
          protocol: 'web_http_html',
          display_name: 'Web HTTP/HTML',
          status: 'supported',
        },
        {
          id: 'sap_gui',
          protocol: 'sap_gui',
          display_name: 'SAP GUI',
          status: 'external_runner',
          runner_requirement: 'External SAP GUI runner bridge',
        },
      ],
    })
    apiMock.importEnterpriseArchive.mockResolvedValue({
      script: {
        name: 'Demo Enterprise Script Archive',
        protocol: 'http',
        actions: [{ name: 'Homepage' }, { name: 'Submit Order' }, { name: 'Confirmation' }],
        metadata: {
          import: {
            source: 'enterprise_script_archive',
            source_script_name: 'Demo.usr',
            preserved: {
              runtime_files: { 'default.cfg': {} },
              parameter_files: ['LoginUsers.prm'],
              parameter_file_sections: {
                'LoginUsers.prm': {
                  LoginUser: {
                    Type: 'File',
                    Table: 'Users.dat',
                    ColumnName: 'username',
                    SelectNextRow: 'Sequential',
                    UpdateValueOn: 'Each Iteration',
                  },
                },
              },
              correlation_suggestions: [
                {
                  name: 'SessionId',
                  source: 'web_reg_save_param',
                  expression: 'LB=sessionId= RB=&',
                  sample_value: 'abc123',
                  found_at: 'Step 1',
                  used_at: ['Step 2', 'Step 3'],
                },
              ],
              runtime_settings_migration_readiness: {
                score_pct: 72,
                blocked: true,
                summary: 'Migration readiness score 72%. Blocking runtime settings matched the selected block statuses: partial.',
                blocking_statuses: ['partial'],
                blocking_settings: [
                  {
                    id: 'logging',
                    area: 'Logging',
                    concept: 'Log level, error-only, and extended logging options',
                    status: 'partial',
                    runtime_files: ['default.cfg'],
                  },
                ],
              },
              runtime_settings_parity: [
                {
                  id: 'run_logic_iterations',
                  area: 'Run Logic',
                  concept: 'Iterations',
                  status: 'executed',
                  runtime_files: ['default.cfg'],
                },
                {
                  id: 'logging',
                  area: 'Logging',
                  concept: 'Log level, error-only, and extended logging options',
                  status: 'partial',
                  runtime_files: ['default.cfg'],
                },
              ],
              project_settings: { General: { Type: 'Web' } },
              unsupported_functions: ['web_set_max_html_param_len'],
              source_review: sourceReviewFixture,
            },
          },
        },
        data_sources: [
          {
            name: 'users',
            type: 'csv',
            first_row_header: true,
            inline_data: 'username\nalice\nbob',
          },
        ],
      },
      warnings: ['manual review recommended'],
      unsupported_elements: ['web_set_max_html_param_len'],
      assumptions: [],
      review_sections: [
        {
          key: 'unsupported_elements',
          title: 'Unsupported Source Elements',
          severity: 'blocker',
          summary: 'These source constructs were preserved for review but were not converted into executable APEX Load actions.',
          items: ['web_set_max_html_param_len'],
        },
        {
          key: 'preserved_metadata',
          title: 'Preserved Source Metadata',
          severity: 'info',
          summary: 'Source project metadata was saved with the generated script for audit and repair workflows.',
          items: ['Project file: Demo.usr'],
        },
      ],
      repair_suggestions: [
        {
          id: 'unsupported:web-set-max-html-param-len',
          category: 'unsupported',
          severity: 'blocker',
          title: 'Replace unsupported web_set_max_html_param_len',
          description: 'Review the preserved source construct.',
          action: 'Open the generated script in the visual editor.',
          target_action: 'Homepage',
        },
        {
          id: 'runtime:review-preserved-settings',
          category: 'runtime',
          severity: 'info',
          title: 'Review preserved runtime settings',
          description: 'The source archive included source runtime metadata that may not all execute natively in APEX Load yet.',
          action: 'Compare the preserved runtime file and project settings against the generated APEX Load config before promoting the script.',
        },
      ],
      summary: {
        project_file: 'Demo.usr',
        mapped_runtime_file: 'default.cfg',
        project_sections: ['Actions', 'General'],
        runtime_files: ['default.cfg'],
        source_review: sourceReviewFixture,
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Migration readiness score 100%. No imported runtime settings matched the selected block statuses: blocked, partial, compatibility_only.',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
        unsupported_function_count: 1,
      },
      stats: {
        total_functions: 12,
        converted_actions: 1,
        extractors: 1,
        think_times: 2,
        transactions: 1,
        skipped: 0,
      },
    })
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue({
      script: {
        name: 'Demo Enterprise Script Archive',
        protocol: 'http',
        actions: [{ name: 'Homepage' }],
        metadata: {
          import: {
            source: 'enterprise_script_archive',
            preserved: {
              source_review: sourceReviewFixture,
            },
          },
        },
      },
      warnings: ['validation review'],
      unsupported_elements: ['web_set_max_html_param_len'],
      assumptions: [],
      review_sections: [
        {
          key: 'unsupported_elements',
          title: 'Unsupported Source Elements',
          severity: 'blocker',
          summary: 'These source constructs were preserved for review but were not converted into executable APEX Load actions.',
          items: ['web_set_max_html_param_len'],
        },
      ],
      repair_suggestions: [],
      summary: {
        project_file: 'Demo.usr',
        mapped_runtime_file: 'default.cfg',
        project_sections: ['Actions', 'General'],
        runtime_files: ['default.cfg'],
        source_review: sourceReviewFixture,
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Migration readiness score 100%. No imported runtime settings matched the selected block statuses: blocked, partial, compatibility_only.',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
        unsupported_function_count: 1,
      },
      stats: {
        total_functions: 12,
        converted_actions: 1,
        extractors: 1,
        think_times: 2,
        transactions: 1,
        skipped: 0,
      },
    })
    apiMock.createScript.mockImplementation(async (script: { name?: string; protocol?: string; version?: string }) => ({
      id: 'saved-script',
      name: script.name || 'Saved Script',
      protocol: script.protocol || 'http',
      version: script.version || '1.0.0',
      created_at: '2026-05-17T00:00:00Z',
      script,
    }))
    apiMock.saveEnterpriseArchiveImport.mockImplementation(async (payload: {
      scripts: Array<{ name?: string; protocol?: string; version?: string; project_id?: string }>
      folder_id?: string | null
    }) => {
      const scripts = await Promise.all(payload.scripts.map(script => (
        apiMock.createScript(script, script.project_id, payload.folder_id ?? undefined)
      )))
      return { scripts, count: scripts.length }
    })
    apiMock.deleteScript.mockResolvedValue({ deleted: 'saved-script' })
    apiMock.createAuthoringSession.mockResolvedValue({
      id: 'review-session',
      name: 'SAP GUI review artifact',
      source: 'source_review_artifact',
      status: 'reviewing',
      created_at: '2026-05-17T00:00:00Z',
      updated_at: '2026-05-17T00:00:00Z',
      last_accessed_at: '2026-05-17T00:00:00Z',
    })
    apiMock.startDraftBrowserReplaySession.mockResolvedValue({
      script_id: '',
      replay_session_id: 'draft-browser-validation',
      session: {
        id: 'draft-browser-validation',
        status: 'running',
        group: 'default',
        protocol: 'browser',
        current_event_index: 0,
      },
      warnings: [],
    })
    apiMock.applyImportParameterization.mockResolvedValue({
      script: {
        name: 'Parameterized Enterprise Script',
        version: '1.0.0',
        protocol: 'http',
        actions: [{ name: 'Get Order', type: 'request', method: 'GET', target: '/orders?customer_id={{var.customer_id}}' }],
      },
      diffs: [{ kind: 'value_replaced', path: '/actions/0/target', suggestion_id: 'pz_enterprise_customer' }],
      applied_count: 1,
    })
    apiMock.getProjectSecretStatuses.mockResolvedValue({
      project_id: 'project-1',
      capabilities: { provider: 'database', writable: true, create_supported: true, replace_supported: true },
      secrets: [],
    })
    apiMock.createProjectSecrets.mockResolvedValue({ project_id: 'project-1', secrets: [], count: 0 })
    apiMock.migrateImportSecrets.mockResolvedValue({ project_id: 'project-1', secrets: [], count: 0 })
    apiMock.discardImportSecretSession.mockResolvedValue(undefined)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
  })

  it('saves validated archives despite a failed ZIP and retains saved receipts when adding more files', async () => {
    const onImported = vi.fn()
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => {
      if (file.name === 'broken.zip') throw new Error('Invalid ZIP archive')
      return executableEnterpriseResult({ name: file.name, protocol: 'http', actions: [{ name: 'Home' }] })
    })
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => executableEnterpriseResult({
      name: file.name, protocol: 'http', actions: [{ name: 'Home' }],
    }))
    apiMock.saveEnterpriseArchiveImport.mockImplementation(async ({ scripts }: { scripts: Array<{ name: string }> }) => ({
      scripts: scripts.map(script => ({ id: script.name, name: script.name, protocol: 'http', version: '1.0', created_at: '2026-09-09', script })),
      count: scripts.length,
    }))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" folderId="folder-1" onImported={onImported} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[accept*=".usz"]')!
    const add = async (names: string[]) => {
      await act(async () => {
        Object.defineProperty(fileInput, 'files', { configurable: true, value: names.map(name => new File(['zip'], name)) })
        fileInput.dispatchEvent(new Event('change', { bubbles: true }))
      })
    }
    await add(['one.zip', 'two.zip', 'broken.zip'])
    await clickImportAction(container, 'Validate Only')
    const save = findButton(container, 'Save Ready Scripts and Continue Importing')!
    expect(save.disabled).toBe(false)
    await clickButton(save)
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledWith(expect.objectContaining({ folder_id: 'folder-1', scripts: [
      expect.objectContaining({ name: 'one.zip', project_id: 'project-1' }),
      expect.objectContaining({ name: 'two.zip', project_id: 'project-1' }),
    ] }))
    expect(onImported).toHaveBeenLastCalledWith(expect.objectContaining({ stayInImportReview: true }))
    expect(container.textContent).toContain('2 scripts saved')
    expect(container.textContent).toContain('1 archive failed')
    expect(findButton(container, 'Import More Files')).toBeDefined()
    await add(['three.zip'])
    apiMock.validateEnterpriseArchiveImport.mockClear()
    await clickImportAction(container, 'Validate Only')
    expect(apiMock.validateEnterpriseArchiveImport.mock.calls.map(([file]) => file.name)).toEqual(['broken.zip', 'three.zip'])
    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[1][0].scripts).toHaveLength(1)
    expect(container.textContent).toContain('3 scripts saved')
    await clickButton(findButton(container, 'Open one.zip in Visual Editor')!)
    expect(onImported).toHaveBeenLastCalledWith({ scripts: [expect.objectContaining({ id: 'one.zip' })] })
  })

  it('expands a collection into independent project reviews and revalidates a member from the original upload', async () => {
    const outer = new File(['archive'], 'collection.zip')
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (_file: File, options: { archive_member?: string }) => {
      if (options.archive_member) return executableEnterpriseResult({ name: 'Web', protocol: 'http', actions: [{ name: 'Home' }] })
      return { archive_collection: true, archives: [
        { source_name: 'Web.USZ', source_size: 1024, response: executableEnterpriseResult({ name: 'Web', protocol: 'http', actions: [{ name: 'Home' }] }) },
        { source_name: 'Broken.USZ', source_size: 5, error: 'Invalid ZIP archive' },
      ] }
    })
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" initialFiles={[outer]} />))
    await flushPromises()
    await clickImportAction(container, 'Validate Only')
    expect(container.querySelectorAll('.lr-file-row')).toHaveLength(2)
    expect(container.textContent).toContain('Web.USZ')
    expect(container.textContent).toContain('Broken.USZ')
    expect(container.textContent).toContain('from collection.zip')
    expect(container.textContent).toContain('1.00 KB')
    expect(container.querySelectorAll('.lr-file-row.failed')).toHaveLength(1)
    apiMock.validateEnterpriseArchiveImport.mockClear()
    await clickImportAction(container, 'Validate Only')
    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledWith(outer, expect.objectContaining({ archive_member: 'Web.USZ' }))
    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledWith(outer, expect.objectContaining({ archive_member: 'Broken.USZ' }))
  })

  it('counts reviewed members alongside standalone archives in a mixed upload batch', async () => {
    const outer = new File(['archive'], 'collection.zip')
    const standalone = new File(['archive'], 'Direct.USZ')
    const result = (name: string) => executableEnterpriseResult({ name, protocol: 'http', actions: [{ name: 'Home' }] })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => file === outer
      ? { archive_collection: true, archives: [
          { source_name: 'First.USZ', response: result('First') },
          { source_name: 'Second.USZ', response: result('Second') },
          { source_name: 'Broken.USZ', error: 'Invalid ZIP archive' },
        ] }
      : result('Direct'))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" initialFiles={[outer, standalone]} />))
    await flushPromises()
    await clickImportAction(container, 'Validate Only')

    expect(container.querySelectorAll('.lr-file-row')).toHaveLength(4)
    expect(container.textContent).toContain('Validated 3 of 4 enterprise script archives; 1 failed.')
    const picker = container.querySelector<HTMLSelectElement>('.lr-review-project-picker select')!
    expect(picker.closest('label')?.textContent).toContain('Review imported project')
    expect(picker.options).toHaveLength(4)
    expect(Array.from(picker.options).some(option => option.textContent?.includes('Broken.USZ — Failed'))).toBe(true)
    await act(async () => {
      picker.value = Array.from(picker.options).find(option => option.textContent?.startsWith('Second.USZ'))!.value
      picker.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('.lr-file-row.active')?.textContent).toContain('Second.USZ')
    expect(container.querySelector<HTMLSelectElement>('.lr-review-project-picker select')?.value).toBe(picker.value)
    const secondPicker = container.querySelector<HTMLSelectElement>('.lr-review-project-picker select')!
    await act(async () => {
      secondPicker.value = Array.from(secondPicker.options).find(option => option.textContent?.startsWith('Broken.USZ'))!.value
      secondPicker.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('.lr-file-row.active')?.textContent).toContain('Broken.USZ')
    const failedPicker = container.querySelector<HTMLSelectElement>('.lr-review-project-picker select')!
    expect(failedPicker.options).toHaveLength(4)
    await act(async () => {
      failedPicker.value = Array.from(failedPicker.options).find(option => option.textContent?.startsWith('First.USZ'))!.value
      failedPicker.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('.lr-file-row.active')?.textContent).toContain('First.USZ')
  })

  it('accepts a VuGen USZ archive without a ZIP MIME type', async () => {
    const archive = new File(['archive'], 'Direct.USZ')
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(executableEnterpriseResult({ name: 'Direct', protocol: 'http', actions: [{ name: 'Home' }] }))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" initialFiles={[archive]} />))
    await flushPromises()
    expect(container.querySelector('input[accept=".zip,.ZIP,.usz,.USZ,application/zip"]')).not.toBeNull()
    await clickImportAction(container, 'Validate Only')
    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledWith(archive, expect.objectContaining({ project_id: 'project-1' }))
  })

  it('hides Salesforce controls until the advanced manual override is selected', async () => {
    await act(async () => root.render(<EnterpriseArchiveImport />))
    const conversionOptions = container.querySelector('#migration-block-policy-options')!
    const policy = conversionOptions.querySelector('.lr-advanced-policy')!
    expect(conversionOptions.querySelector('.lr-har-panel')).toBeNull()
    const override = Array.from(policy.querySelectorAll('label')).find(label => label.textContent?.includes('Show Salesforce migration options'))!.querySelector<HTMLInputElement>('input')!
    await act(async () => override.click())
    const salesforce = conversionOptions.querySelector<HTMLDetailsElement>('.lr-har-panel')!
    expect(policy.nextElementSibling).toBe(salesforce)
    expect(salesforce.querySelector('summary')?.textContent).toBe('Salesforce migration options')
    const nativeDraft = salesforce.querySelector<HTMLInputElement>('input[type="checkbox"]')!
    expect(nativeDraft.checked).toBe(false)
    expect(salesforce.textContent).toContain('selects the Salesforce-aware HTTP draft as the import output')
    await act(async () => nativeDraft.click())
    await act(async () => override.click())
    // An active output choice must remain visible even after hiding the override.
    expect(conversionOptions.querySelector('.lr-har-panel')).not.toBeNull()
    await act(async () => nativeDraft.click())
    expect(conversionOptions.querySelector('.lr-har-panel')).toBeNull()
  })

  it.each([true, false])('shows Salesforce controls only for a detected review (%s)', async detected => {
    const archive = new File(['archive'], 'Demo.usz')
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(executableEnterpriseResult(
      { name: 'Demo', protocol: 'http', actions: [{ name: 'Home' }] },
      { summary: { project_file: 'Demo.usr', salesforce_review: { detected } } },
    ))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" initialFiles={[archive]} />))
    await flushPromises()
    await clickImportAction(container, 'Validate Only')
    const panel = container.querySelector('.lr-har-panel')
    expect(Boolean(panel)).toBe(detected)
    if (detected) {
      expect(panel?.querySelector<HTMLInputElement>('input')?.checked).toBe(false)
      expect(panel?.textContent).toContain('same recording')
    }
    expect(apiMock.validateEnterpriseArchiveImport.mock.calls[0][1].salesforce_native).toBeUndefined()
  })

  it('opts into draft expiration from advanced migration policy', async () => {
    const file = new File(['zip'], 'script.zip', { type: 'application/zip' })
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult({
      id: 'script',
      name: 'Script',
      protocol: 'http',
      config: {},
      actions: [],
    }))
    await act(async () => root.render(<EnterpriseArchiveImport />))
    const policy = container.querySelector('.lr-advanced-policy')!
    const expirationLabel = Array.from(policy.querySelectorAll('label')).find(label => label.textContent?.includes('Expire converted drafts after 30 minutes'))
    const expirationInput = expirationLabel?.querySelector<HTMLInputElement>('input[type="checkbox"]')
    expect(expirationInput?.checked).toBe(false)
    await act(async () => expirationInput?.click())

    const fileInput = container.querySelector<HTMLInputElement>('input[accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [file] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledWith(file, expect.objectContaining({
      expire_draft: true,
    }))
  })

  it('renders the import close action as a Back button', async () => {
    const onClose = vi.fn()

    await act(async () => {
      root.render(<EnterpriseArchiveImport onClose={onClose} />)
    })

    const closeButtons = Array.from(container.querySelectorAll('button'))
      .filter(button => button.textContent?.trim() === 'Back')
    expect(closeButtons).toHaveLength(1)

    await act(async () => {
      closeButtons[0]?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('persists a legitimate exact [REDACTED] literal when no structural credential requirement is present', async () => {
    const exactScript = {
      name: 'Literal Redacted Marker',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://example.test' },
      actions: [{
        name: 'Post marker',
        type: 'request',
        method: 'POST',
        target: '/markers',
        body: 'status=[REDACTED]',
      }],
    }
    const result = executableEnterpriseResult(exactScript)
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(result)
    apiMock.importEnterpriseArchive.mockResolvedValueOnce(result)

    await act(async () => {
      root.render(<EnterpriseArchiveImport projectId="project-1" />)
    })
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['zip'], 'literal-marker.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      actions: [expect.objectContaining({ body: 'status=[REDACTED]' })],
    }), 'project-1', undefined)
  })

  it('queues a dropped VuGen folder as one source and ignores drags without files', async () => {
    await act(async () => root.render(<EnterpriseArchiveImport />))
    const live = () => container.querySelector('.drop-ingest-live')?.textContent || ''
    // A dragged text selection carries no files, so nothing is read or reported.
    await dropOnArchiveZone(container, { items: [{ kind: 'string' }], files: [] })
    expect(live()).toBe('')
    expect(container.querySelector('.lr-file-row')).toBeNull()

    await dropOnArchiveZone(container, droppedFolder('Checkout', ['Checkout.usr', 'Action.c']))
    expect(container.textContent).toContain('1 source queued')
    expect(live()).toBe('Reading folder…')
    await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 500)) })
    expect(live()).toBe('Folder added')
  })

  it('leaves out operating-system files dropped with archives or inside a folder', async () => {
    const files = [
      new File(['zip'], 'Checkout.zip', { type: 'application/zip' }),
      new File(['Bud1'], '.DS_Store'),
      new File(['appledouble'], '._Checkout.zip'),
    ]
    await act(async () => root.render(<EnterpriseArchiveImport initialFiles={files} />))
    await flushPromises()
    expect(container.querySelectorAll('.lr-file-row')).toHaveLength(1)
    expect(container.textContent).not.toContain('unsupported file')

    // A ._ resource fork of the .usr is not a second project file.
    await dropOnArchiveZone(container, droppedFolder('Search', ['Search.usr', 'Action.c', '.DS_Store', '._Search.usr']))
    await act(async () => { await new Promise(resolve => window.setTimeout(resolve, 500)) })
    expect(container.textContent).not.toContain('is not a VuGen script folder')
    expect(container.textContent).toContain('2 sources queued')
  })

  it('reports a dropped folder that cannot be read', async () => {
    await act(async () => root.render(<EnterpriseArchiveImport />))
    const unreadable = { isFile: false, isDirectory: true, name: 'Locked', createReader: () => ({ readEntries: (_resolve: unknown, reject: (error: Error) => void) => reject(new Error('Locked could not be opened.')) }) }
    await dropOnArchiveZone(container, { items: [{ kind: 'file', webkitGetAsEntry: () => unreadable, getAsFile: () => null }], files: [] })
    expect(container.textContent).toContain('Locked could not be opened.')
    expect(container.querySelector('.lr-file-row')).toBeNull()
  })

  it('offers archives and a VuGen folder from buttons inside the drop zone', async () => {
    await act(async () => {
      root.render(<EnterpriseArchiveImport />)
    })

    const dropzone = container.querySelector<HTMLElement>('.lr-dropzone')
    const archiveInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')
    const folderInput = container.querySelector<HTMLInputElement>('input[type="file"][webkitdirectory]')
    expect(dropzone?.getAttribute('role')).toBe('group')
    const archiveClick = archiveInput ? vi.spyOn(archiveInput, 'click') : null
    const folderClick = folderInput ? vi.spyOn(folderInput, 'click') : null
    const inside = (label: string) => Array.from(dropzone?.querySelectorAll('button') || []).find(button => button.textContent === label)

    await clickButton(inside('browse for archives')!)
    await clickButton(inside('choose a VuGen folder')!)

    // Each button opens only its own picker, not the drop zone's archive click too.
    expect(archiveClick).toHaveBeenCalledTimes(1)
    expect(folderClick).toHaveBeenCalledTimes(1)
  })

  it('paginates a high-cardinality archive queue with keyboard selection across pages', async () => {
    const files = Array.from({ length: 51 }, (_unused, index) => (
      new File(['zip'], `archive-${String(index + 1).padStart(2, '0')}.zip`, { type: 'application/zip' })
    ))
    await act(async () => root.render(<EnterpriseArchiveImport initialFiles={files} />))
    await flushPromises()

    expect(container.querySelectorAll('.lr-file-row')).toHaveLength(50)
    expect(container.textContent).toContain('Showing 1–50 of 51')
    const next = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.includes('Next archives'))!
    await act(async () => next.click())
    expect(container.querySelectorAll('.lr-file-row')).toHaveLength(1)
    expect(container.textContent).toContain('archive-51.zip')
    expect(container.textContent).toContain('Showing 51–51 of 51')

    const selected = container.querySelector<HTMLButtonElement>('.lr-file-row-select')!
    await act(async () => {
      selected.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }))
    })
    expect(container.querySelectorAll('.lr-file-row')).toHaveLength(50)
    const active = Array.from(container.querySelectorAll<HTMLButtonElement>('.lr-file-row-select'))
      .find(button => button.getAttribute('aria-pressed') === 'true')!
    expect(active.textContent).toContain('archive-50.zip')
    expect(document.activeElement).toBe(active)
  })

  it('layers import modal dialogs above the sticky app chrome', async () => {
    // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
    const { readFileSync } = await import('node:fs')
    const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
    const importCss = readFileSync(`${cwd}/src/components/EnterpriseArchiveImport.css`, 'utf8') as string
    const backdropRule = cssRule(importCss, '.lr-modal-backdrop')

    expect(backdropRule).toContain('z-index: 220;')
  })

  it('renders enterprise protocol import coverage with JMeter-style cards and full details', async () => {
    apiMock.getEnterpriseArchiveSupportMatrix.mockResolvedValueOnce({
      support_matrix: [],
      notes: [],
      tested_examples: [],
      protocol_support_matrix: [
        { id: 'web_http_html', protocol: 'web_http_html', display_name: 'Web HTTP/HTML', status: 'supported' },
        { id: 'database', protocol: 'database', display_name: 'SQL / ODBC-style Database', status: 'supported' },
        { id: 'dns', protocol: 'dns', display_name: 'DNS', status: 'supported' },
        { id: 'web_services', protocol: 'web_services', display_name: 'Web Services', status: 'supported' },
        { id: 'mapi', protocol: 'mapi', display_name: 'MAPI', status: 'review_only', notes: 'Preserved for review.' },
        { id: 'sap_gui', protocol: 'sap_gui', display_name: 'SAP GUI', status: 'external_runner', runner_requirement: 'External SAP GUI runner bridge' },
      ],
      java_import_surface_matrix: [
        {
          id: 'java-web-http',
          area: 'HTTP',
          construct: 'web.* / HttpURLConnection / HttpClient / Apache HttpClient',
          status: 'supported',
          execution_status: 'external_runner_required',
          fields: ['url', 'method', 'headers', 'body'],
          notes: 'Detected for source review; the complete archive remains in one source-order-preserving java_vuser draft.',
        },
        {
          id: 'java-jdbc',
          area: 'Database',
          construct: 'java.sql DriverManager/Connection/PreparedStatement',
          status: 'supported',
          execution_status: 'external_runner_required',
          fields: ['sql', 'query', 'exec'],
          notes: 'Detected for source review; the complete archive remains in one source-order-preserving java_vuser draft.',
        },
        {
          id: 'java-no-runtime-surfaces',
          area: 'Review',
          construct: 'RMI, EJB, CORBA, SAP GUI Java, Jacada, Oracle NCA, Tuxedo',
          status: 'supported',
          execution_status: 'external_runner_required',
          review_required: true,
          notes: 'Detected for source review; the complete archive remains in one source-order-preserving java_vuser draft.',
        },
      ],
      java_http_idiom_matrix: [
        { id: 'java-web-custom-request', area: 'HTTP', construct: 'web.customRequest', status: 'supported', execution_status: 'external_runner_required', fields: ['name', 'URL', 'Method', 'Body'], notes: 'Detected for source review; the complete archive remains combined.' },
      ],
      java_jms_idiom_matrix: [
        { id: 'java-jms-publish-consume', area: 'JMS', construct: 'producer.send / consumer.receive', status: 'supported', execution_status: 'external_runner_required', fields: ['jms_publish', 'jms_consume'], notes: 'Detected for source review; the complete archive remains combined.' },
      ],
      java_jdbc_idiom_matrix: [
        { id: 'java-jdbc-query', area: 'JDBC', construct: 'PreparedStatement.executeQuery', status: 'supported', execution_status: 'external_runner_required', fields: ['select_sql'], notes: 'Detected for source review; the complete archive remains combined.' },
      ],
    })

    await act(async () => {
      root.render(
        <EnterpriseArchiveCoverageHarness>
          <EnterpriseArchiveImport />
        </EnterpriseArchiveCoverageHarness>,
      )
    })

    await flushPromises()

    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Import Coverage')).toBe(false)
    const coverageTab = container.querySelector<HTMLButtonElement>('#import-right-rail-tab-coverage')!
    expect(coverageTab).toBeTruthy()
    await act(async () => {
      coverageTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const coverage = container.querySelector('#import-right-rail-panel-coverage') as HTMLElement | null
    expect(coverage).not.toBeNull()
    expect(coverage?.hidden).toBe(false)
    expect(coverage?.querySelector('.import-coverage-rail-summary')).not.toBeNull()

    const executableCard = coverage?.querySelector('[data-coverage-summary="executable"]') as HTMLElement | null
    expect(executableCard).not.toBeNull()
    expect(executableCard?.textContent).toContain('4 protocols')
    expect(executableCard?.textContent).toContain('Web HTTP/HTML')
    expect(executableCard?.textContent).toContain('SQL / ODBC-style Database')
    expect(executableCard?.textContent).toContain('DNS')
    expect(executableCard?.textContent).toContain('Web Services')

    const executableDetails = coverage?.querySelector('details[data-coverage="executable"]') as HTMLDetailsElement | null
    expect(executableDetails).not.toBeNull()
    expect(executableDetails?.textContent).toContain('Web HTTP/HTML')
    expect(executableDetails?.textContent).toContain('SQL / ODBC-style Database')
    expect(executableDetails?.textContent).toContain('DNS')
    expect(executableDetails?.textContent).toContain('Web Services')

    const externalRunnerDetails = coverage?.querySelector('details[data-coverage="external_runner_required"]') as HTMLDetailsElement | null
    expect(externalRunnerDetails?.textContent).toContain('SAP GUI')
    expect(externalRunnerDetails?.textContent).toContain('Requires External SAP GUI runner bridge.')

    const javaCoverage = coverage?.querySelector('[aria-label="java vuser import coverage"]') as HTMLElement | null
    expect(javaCoverage).not.toBeNull()
    expect(javaCoverage?.textContent).toContain('Java Vuser Import Coverage')
    expect(javaCoverage?.textContent).toContain('HTTP: web.* / HttpURLConnection / HttpClient / Apache HttpClient')
    expect(javaCoverage?.textContent).toContain('Supported / External Runner Required')
    expect(javaCoverage?.textContent).toContain('Database: java.sql DriverManager/Connection/PreparedStatement')
    expect(javaCoverage?.textContent).toContain('Review: RMI, EJB, CORBA, SAP GUI Java, Jacada, Oracle NCA, Tuxedo')
    expect(javaCoverage?.textContent).toContain('Supported / External Runner Required / Review required')
    expect(javaCoverage?.textContent).toContain('HTTP, JDBC, JMS, SOAP, and custom Java remain together')
    expect(javaCoverage?.textContent).toContain('java_vuser_persistent_lifecycle_v1')
    expect(javaCoverage?.textContent).toContain('java_vuser_session_frame_token_v1')

    const javaHTTPDetails = coverage?.querySelector('details[data-coverage="java_http"]') as HTMLDetailsElement | null
    const javaJMSDetails = coverage?.querySelector('details[data-coverage="java_jms"]') as HTMLDetailsElement | null
    const javaJDBCDetails = coverage?.querySelector('details[data-coverage="java_jdbc"]') as HTMLDetailsElement | null
    expect(javaHTTPDetails?.textContent).toContain('web.customRequest')
    expect(javaHTTPDetails?.textContent).toContain('complete archive remains combined')
    expect(javaJMSDetails?.textContent).toContain('producer.send / consumer.receive')
    expect(javaJDBCDetails?.textContent).toContain('PreparedStatement.executeQuery')
  })

  it('names the running save step in the review header until the save settles', async () => {
    const importNow = apiMock.importEnterpriseArchive.getMockImplementation()!
    let finishImport: (() => void) | undefined
    apiMock.importEnterpriseArchive.mockImplementationOnce((...args: unknown[]) => new Promise(resolve => {
      finishImport = () => resolve(importNow(...args))
    }))
    await act(async () => root.render(<EnterpriseArchiveImport />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['zip'], 'demo.zip', { type: 'application/zip' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    const status = () => container.querySelector('.lr-validation-review-panel .script-import-review-header [role="status"]')?.textContent || ''
    expect(status()).not.toContain('Saving')

    const save = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-import-review-actions button')).find(button => button.textContent?.trim() === 'Save draft')
    expect(save).toBeTruthy()
    if (!save) return
    await clickButton(save)
    expect(status()).toContain('Saving the draft…')

    finishImport?.()
    await flushPromises()
    await flushPromises()
    expect(status()).not.toContain('Saving the draft…')
  })

  it('imports a zip and saves the converted script', async () => {
    const onImported = vi.fn()
    apiMock.createScript.mockResolvedValueOnce({
      id: 'saved-script',
      name: 'Demo Enterprise Script Archive',
      protocol: 'http',
      version: '1.0.0',
      created_at: '2026-05-17T00:00:00Z',
    })

    await act(async () => {
      root.render(
        <EnterpriseArchiveCoverageHarness>
          <EnterpriseArchiveImport folderId="folder-9" onImported={onImported} />
        </EnterpriseArchiveCoverageHarness>,
      )
    })

    await flushPromises()

    expect(container.textContent).toContain('Protocol-aware detection uses .usr metadata plus source signatures')
    expect(container.textContent).not.toContain('Protocol Import Coverage')
    expect(container.querySelector('.lr-conversion-row')).not.toBeNull()
    expect(container.querySelector('.lr-import-actions-card')).not.toBeNull()
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Import Coverage')).toBe(false)
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent?.includes('Runtime settings coverage'))).toBe(false)
    expect(container.textContent).toContain('Selected migration block policy: Blocked')
    expect(Array.from(container.querySelectorAll<HTMLInputElement>('.lr-advanced-policy input')).every(input => !input.checked)).toBe(true)
    expect(container.querySelector('[role="dialog"]')).toBeNull()

    const coverageTab = container.querySelector<HTMLButtonElement>('#import-right-rail-tab-coverage')!
    expect(coverageTab).toBeTruthy()
    await act(async () => {
      coverageTab.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    const coveragePanel = container.querySelector<HTMLElement>('#import-right-rail-panel-coverage')!
    expect(coveragePanel.hidden).toBe(false)
    expect(coveragePanel.textContent).toContain('Executable')
    expect(coveragePanel.textContent).toContain('External Runner')
    expect(coveragePanel.querySelector('[data-coverage-summary="executable"]')).not.toBeNull()
    expect(coveragePanel.textContent).toContain('Runtime settings coverage')
    expect(coveragePanel.textContent).toContain('Executed')
    expect(coveragePanel.textContent).toContain('HTTP: Timeouts, redirects, and connection reuse')
    expect(coveragePanel.textContent).toContain('Tested examples')
    expect(coveragePanel.textContent).toContain('Known caveats')
    expect(coveragePanel.textContent).toContain('Streaming settings execute in the HTTP runtime for media-like responses')

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const convertButton = findButton(container, 'Save to script library')
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }
    expect(convertButton.disabled).toBe(true)

    await clickImportAction(container, 'Validate Only')
    await flushPromises()

    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledWith(file, {
      name: undefined,
      project_id: undefined,
      base_url: undefined,
      include_assertions: true,
      preserve_transactions: true,
      migration_block_statuses: ['blocked'],
    })
    expect(container.textContent).toContain('Review and resolve')
    // Once reviewed, saving lives only in the review header.
    expect(container.querySelectorAll('.lr-import-action-buttons button')).toHaveLength(1)
    const reviewSaveButton = findButton(container, 'Save to script library')
    expect(reviewSaveButton).toBeTruthy()
    expect(reviewSaveButton?.closest('.script-import-review-actions')).toBeTruthy()
    expect(reviewSaveButton?.disabled).toBe(false)
    if (!reviewSaveButton) return

    await clickButton(reviewSaveButton)

    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledWith(file, {
      name: undefined,
      project_id: undefined,
      base_url: undefined,
      include_assertions: true,
      preserve_transactions: true,
      migration_block_statuses: ['blocked'],
    })
    expect(container.textContent).toContain('Review')
    expect(container.querySelector('[aria-label="enterprise protocol import coverage"]')).toBeNull()
    const conversionReviewTabs = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Script archive review sections"] [role="tab"]'))
    // Tab names may carry the unresolved count; compare the section labels.
    expect(conversionReviewTabs.map(tab => (tab.getAttribute('aria-label') || tab.textContent || '').replace(/, \d+ unresolved grouped issues?$/, ''))).toEqual([
      'Review',
      'Credentials',
      'Data & parameters',
      'Runtime settings',
      'DSL Preview',
      'Source Mapping',
    ])
    expect(conversionReviewTabs[0]?.getAttribute('aria-selected')).toBe('true')
    expect(container.textContent).toContain('Demo Enterprise Script Archive')
    expect(container.querySelector('.script-import-review-original-diagnostics')).toBeNull()
    expect(container.querySelector('.lr-issue-queue')?.textContent).toContain('manual review recommended')
    expect(container.textContent).toContain('Unsupported source functions (1)')
    expect(container.textContent).toContain('Converter assessments (2)')
    expect(container.textContent).toContain('Original repair suggestions (2)')
    expect(container.querySelectorAll('.import-evidence-reports > details')).toHaveLength(2)
    expect(container.querySelector<HTMLDetailsElement>('.import-conversion-details')?.open).toBe(false)
    expect(container.querySelectorAll('.lr-stat')).toHaveLength(0)
    const transactionFact = Array.from(container.querySelectorAll('.import-evidence-facts > div')).find(row => row.querySelector('dt')?.textContent === 'Transactions')
    expect(transactionFact?.querySelector('dd')?.textContent).toBe('1')
    expect(container.textContent).toContain('Replace unsupported web_set_max_html_param_len')
    expect(container.textContent).toContain('Review preserved runtime settings')
    expect(container.textContent).toContain('Unsupported Source Elements')
    expect(container.textContent).toContain('blocker')
    expect(container.textContent).toContain('web_set_max_html_param_len')
    expect(container.textContent).toContain('Demo.usr')
    expect(container.textContent).toContain('Requires decision')
    // Runtime settings open on what needs a decision.
    expect(container.querySelector<HTMLInputElement>('.import-runtime-summary input[aria-label="Requires decision"]')?.checked).toBe(true)
    expect(container.querySelector<HTMLInputElement>('.import-runtime-summary input[aria-label="Mapped"]')?.checked).toBe(false)
    expect(container.textContent).toContain('Correlation suggestions')
    expect(container.textContent).toContain('SessionId')
    expect(container.textContent).toContain('Found in Step 1')
    expect(container.textContent).toContain('Used in Step 2, Step 3')
    expect(container.textContent).toContain('Unmapped parameter source sections')
    expect(container.textContent).toContain('LoginUsers.prm')
    expect(container.textContent).toContain('ColumnName: username')
    expect(container.textContent).toContain('Table: Users.dat')
    expect(container.textContent).toContain('Data sources')
    expect(container.querySelector('.import-settings-table')).not.toBeNull()
    expect(container.querySelector('.lr-source-inventory')).toBeNull()

    await clickButton(findButton(container, 'Source Mapping')!)
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 40)) })
    expect(conversionReviewTabs.find(tab => tab.textContent === 'Source Mapping')?.getAttribute('aria-selected')).toBe('true')
    expect(container.textContent).toContain('Source Mapping')
    expect(container.textContent).toContain('Compare source and draft code')
    expect(container.textContent).toContain('Action.c:3-5')
    expect(container.textContent).toContain('web_url')
    expect(container.textContent).toContain('"name": "Homepage"')
    const sourceComparison = container.querySelector('.script-import-review-preview-aside')
    expect(sourceComparison?.querySelector('.source-map-review')).not.toBeNull()

    await clickButton(findButton(container, 'DSL Preview')!)
    expect(conversionReviewTabs.find(tab => tab.textContent === 'DSL Preview')?.getAttribute('aria-selected')).toBe('true')
    const review = container.querySelector('.script-import-review')
    const reviewChildren = Array.from(review?.children || [])
    const preview = reviewChildren.find(element => element.classList.contains('script-import-review-preview')) as HTMLDetailsElement | undefined
    expect(preview?.tagName).toBe('DETAILS')
    expect(preview?.open).toBe(true)
    expect(preview?.querySelector('summary h4')?.textContent).toBe('DSL Preview — read-only')
    const dslPreview = preview?.querySelector('pre')?.textContent || ''
    expect(dslPreview).toContain('"name": "Demo Enterprise Script Archive"')
    expect(dslPreview).toContain('"actions": [')
    expect(dslPreview).not.toContain('"script": {')
    expect(review?.querySelector('.script-import-review-preview-aside')?.hasAttribute('hidden')).toBe(true)
    expect(review?.querySelector('.script-import-review-preview-row')).toBeNull()

    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Demo Enterprise Script Archive',
      protocol: 'http',
    }), undefined, 'folder-9')
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({
        name: 'Demo Enterprise Script Archive',
        protocol: 'http',
        script: expect.objectContaining({
          name: 'Demo Enterprise Script Archive',
          metadata: expect.objectContaining({
            import: expect.objectContaining({
              source: 'enterprise_script_archive',
            }),
          }),
        }),
      })],
    }))
  })

  it('saves on the first click when only optional parameterization suggestions remain', async () => {
    const defaultResult = await apiMock.importEnterpriseArchive()
    apiMock.importEnterpriseArchive.mockClear()
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      ...defaultResult,
      script: {
        name: 'Parameterized Enterprise Script',
        version: '1.0.0',
        protocol: 'http',
        actions: [{ name: 'Get Order', type: 'request', method: 'GET', target: '/orders?customer_id=42' }],
      },
      scripts: undefined,
      parameterization: {
        suggestions: [{
          id: 'pz_enterprise_customer',
          kind: 'data_param',
          var_name: 'customer_id',
          replacement: '{{var.customer_id}}',
          sample_value: '42',
          confidence: 0.9,
          rule_id: 'test.enterprise.customer',
          rationale: 'Customer identifier should vary by virtual user',
          auto_apply: true,
          high_risk: false,
          locations: [{ section: 'actions', action_index: 0, action_name: 'Get Order', field: 'target' }],
        }],
        summary: { total: 1, by_kind: { data_param: 1 }, auto_apply_count: 1, review_count: 0, high_risk_count: 0, pre_applied_count: 0 },
      },
      secret_binding_requirements: [],
      summary: {
        ...defaultResult.summary,
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
      },
    })

    await act(async () => {
      root.render(<EnterpriseArchiveImport projectId="project-1" />)
    })
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    const file = new File(['zip-content'], 'parameterized.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [file] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await flushPromises()
    await clickButton(findButton(container, 'Save to script library')!)
    await flushPromises()

    // The suggestions stay optional: the recorded literal is saved as is.
    expect(apiMock.applyImportParameterization).not.toHaveBeenCalled()
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Parameterized Enterprise Script',
      actions: [expect.objectContaining({ target: '/orders?customer_id=42' })],
    }), 'project-1', undefined)
    expect(container.textContent).not.toContain('Review parameterization suggestions before saving.')
  })

  it('opens Shared assets over the review for the secrets its preflight misses, and says which exist on return', async () => {
    const script = { name: 'Missing secrets', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Request', type: 'GET', target: 'https://example.test', headers: { Authorization: '{{secret.API_TOKEN}}' } }] }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script, { preflight: { valid: false, action_count: 1, expected_action_count: 1, data_source_count: 0, parameter_count: 0, missing_secrets: ['API_TOKEN', 'API_USER'], checks: [] } }))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const input = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [new File(['test'], 'missing.zip', { type: 'application/zip' })] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Credentials')!)
    await clickButton(findButton(container, 'Open Secrets')!)
    apiMock.getProjectSecretStatuses.mockResolvedValueOnce({ project_id: 'project-1', capabilities: { provider: 'database', writable: true, create_supported: true, replace_supported: true }, secrets: [{ name: 'API_TOKEN', configured: true }, { name: 'API_USER', configured: false }] })
    await clickButton(findButton(container, 'Close Shared assets secrets')!)
    await flushPromises()
    expect(apiMock.getProjectSecretStatuses).toHaveBeenLastCalledWith('project-1', ['API_TOKEN', 'API_USER'])
    const missing = [...container.querySelectorAll('.import-credentials-introduction li')].map(item => item.textContent)
    expect(missing).toEqual(['API_TOKEN · configured now', 'API_USER'])
    expect(findButton(container, 'Close Shared assets secrets')).toBeFalsy()
  })

  it('saves an inline credential edit from validation without reconverting the source archive', async () => {
    const script = { name: 'Inline credentials', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Request', type: 'GET', target: 'https://example.test', headers: { Authorization: '[REDACTED]' } }] }
    const resolved = { ...script, actions: [{ ...script.actions[0], headers: { Authorization: '{{secret.INLINE_TOKEN}}' } }] }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script, { secret_binding_requirements: [{ id: 'token', path: '/actions/0/headers/Authorization', label: 'Token', suggested_name: 'INLINE_TOKEN', script_index: 0 }] }))
    apiMock.applySecretBindings.mockResolvedValueOnce({ script: resolved, secret_binding_requirements: [] })
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const input = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [new File(['test'], 'inline.zip', { type: 'application/zip' })] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Credentials')!)
    await clickButton(findButton(container, 'Edit credentials')!)
    await clickButton(findButton(container, 'Apply credentials')!)
    await flushPromises()
    expect(apiMock.createScript).not.toHaveBeenCalled()
    await clickButton(findButton(container, 'Save to script library')!)
    await flushPromises()
    expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({ actions: resolved.actions }), 'project-1', undefined)
  })

  it('saves a validated draft in one click when Save prepares its credentials', async () => {
    // Save from validation first applies the credential bindings, which promotes
    // the validated draft in place. The queued save must then save that draft;
    // re-running the conversion discarded the bindings and forced a second click.
    const script = {
      name: 'One click credentials', version: '1.0.0', protocol: 'http', config: {},
      actions: [{ name: 'Request', type: 'GET', target: 'https://example.test', headers: { Authorization: '[REDACTED]' } }],
    }
    const resolved = { ...script, actions: [{ ...script.actions[0], headers: { Authorization: '{{secret.ONE_CLICK_TOKEN}}' } }] }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script, {
      secret_binding_requirements: [{ id: 'token', path: '/actions/0/headers/Authorization', label: 'Token', suggested_name: 'ONE_CLICK_TOKEN', script_index: 0 }],
    }))
    apiMock.applySecretBindings.mockResolvedValueOnce({ script: resolved, secret_binding_requirements: [] })
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const input = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [new File(['test'], 'one-click.zip', { type: 'application/zip' })] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    await clickButton(findButton(container, 'Save to script library')!)
    await flushPromises()

    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1)
    expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({ actions: resolved.actions }), 'project-1', undefined)
  })

  it('saves and opens a validated draft in one click when the editor action prepares its credentials', async () => {
    // A server-attested draft is what turns the editor action into
    // "Save draft and open in Visual Editor".
    const draftMetadata = (token: string) => ({ import: { source: 'enterprise_script_archive', preserved: { server_import_attestation_v1: token } } })
    const script = {
      name: 'One click editor', version: '1.0.0', protocol: 'http', config: {},
      metadata: draftMetadata('attestation-validated-draft'),
      actions: [{ name: 'Request', type: 'GET', target: 'https://example.test', headers: { Authorization: '[REDACTED]' } }],
    }
    const resolved = {
      ...script,
      metadata: draftMetadata('attestation-bound-draft'),
      actions: [{ ...script.actions[0], headers: { Authorization: '{{secret.ONE_CLICK_EDITOR_TOKEN}}' } }],
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script, {
      secret_binding_requirements: [{ id: 'token', path: '/actions/0/headers/Authorization', label: 'Token', suggested_name: 'ONE_CLICK_EDITOR_TOKEN', script_index: 0 }],
    }))
    apiMock.applySecretBindings.mockResolvedValueOnce({ script: resolved, secret_binding_requirements: [] })
    const onImported = vi.fn()
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={vi.fn()} onImported={onImported} />))
    await flushPromises()
    const input = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [new File(['test'], 'one-click-editor.zip', { type: 'application/zip' })] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    await clickButton(findButton(container, 'Save draft and open in Visual Editor')!)
    await flushPromises()

    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1)
    expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({ actions: resolved.actions }), 'project-1', undefined)
    expect(onImported).toHaveBeenCalledTimes(1)
    // Without stayInImportReview the host leaves the import for the editor.
    expect(onImported.mock.calls[0][0]).toEqual(expect.objectContaining({ scripts: [expect.objectContaining({ name: 'One click editor' })] }))
    expect(onImported.mock.calls[0][0].stayInImportReview).toBeUndefined()
  })

  it('saves every reviewed archive when Save prepares credentials for one of several validated archives', async () => {
    const credentialed = {
      name: 'Credentialed archive', version: '1.0.0', protocol: 'http', config: {},
      actions: [{ name: 'Request', type: 'GET', target: 'https://example.test', headers: { Authorization: '[REDACTED]' } }],
    }
    const resolved = { ...credentialed, actions: [{ ...credentialed.actions[0], headers: { Authorization: '{{secret.QUEUE_TOKEN}}' } }] }
    const ready = { name: 'Ready archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => (file.name === 'credentialed.zip'
      ? executableEnterpriseResult(credentialed, {
        secret_binding_requirements: [{ id: 'token', path: '/actions/0/headers/Authorization', label: 'Token', suggested_name: 'QUEUE_TOKEN', script_index: 0 }],
      })
      : executableEnterpriseResult(ready)))
    apiMock.importEnterpriseArchive.mockImplementation(async () => executableEnterpriseResult(ready))
    apiMock.applySecretBindings.mockResolvedValueOnce({ script: resolved, secret_binding_requirements: [] })
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
    await flushPromises()
    const input = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    const credentialedFile = new File(['zip'], 'credentialed.zip', { type: 'application/zip' })
    const readyFile = new File(['zip'], 'ready.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [credentialedFile, readyFile] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()
    await flushPromises()

    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1)
    // Only the archive that was not promoted in place is converted.
    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
    expect(apiMock.importEnterpriseArchive.mock.calls[0][0]).toBe(readyFile)
    expect(apiMock.createScript).toHaveBeenCalledTimes(2)
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({ actions: resolved.actions }), 'project-1', undefined)
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({ name: 'Ready archive' }), 'project-1', undefined)
  })

  it('does not continue saving the remaining archives after the import closes mid-save', async () => {
    const credentialed = {
      name: 'Closed credentialed archive', version: '1.0.0', protocol: 'http', config: {},
      actions: [{ name: 'Request', type: 'GET', target: 'https://example.test', headers: { Authorization: '[REDACTED]' } }],
    }
    const resolved = { ...credentialed, actions: [{ ...credentialed.actions[0], headers: { Authorization: '{{secret.CLOSED_TOKEN}}' } }] }
    const ready = { name: 'Closed ready archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => (file.name === 'closed-credentialed.zip'
      ? executableEnterpriseResult(credentialed, {
        secret_binding_requirements: [{ id: 'token', path: '/actions/0/headers/Authorization', label: 'Token', suggested_name: 'CLOSED_TOKEN', script_index: 0 }],
      })
      : executableEnterpriseResult(ready)))
    apiMock.importEnterpriseArchive.mockImplementation(async () => executableEnterpriseResult(ready))
    apiMock.applySecretBindings.mockResolvedValueOnce({ script: resolved, secret_binding_requirements: [] })
    let finishSave: () => void = () => {}
    apiMock.saveEnterpriseArchiveImport.mockImplementationOnce(() => new Promise(resolve => {
      finishSave = () => resolve({ scripts: [{ id: 'closed-a', name: resolved.name, protocol: 'http', version: '1.0.0', created_at: '2026-10-10T00:00:00Z', script: resolved }], count: 1 })
    }))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
    await flushPromises()
    const input = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [new File(['zip'], 'closed-credentialed.zip'), new File(['zip'], 'closed-ready.zip')] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)

    // The operator leaves the import while the first archive is still saving.
    await act(async () => root.render(<div />))
    await act(async () => { finishSave() })
    await flushPromises()
    await flushPromises()

    expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
  })

  it('inspects a validated archive while another queued archive is still validating', async () => {
    const protectedDraft = (name: string) => ({
      name, version: '1.0.0', protocol: 'http', config: {},
      metadata: { import: { source: 'enterprise_script_archive', preserved: { server_import_attestation_v1: `protected:${name}` } } },
      actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }],
    })
    let finishSecond: (value: unknown) => void = () => {}
    apiMock.validateEnterpriseArchiveImport.mockImplementation((file: File) => (file.name === 'first.zip'
      ? Promise.resolve(executableEnterpriseResult(protectedDraft('first')))
      : new Promise(resolve => { finishSecond = resolve })))
    const inspected = protectedDraft('first')
    const fetchMock = vi.fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>(async () => new Response(JSON.stringify({
      candidate_id: 'protected:first', revision: 'protected:first', script: inspected, before: inspected, findings: [],
      readiness: { replay_ready: true, blocking_codes: [] }, expires_at: '2099-09-19', fidelity_report: {},
    }), { status: 200, headers: { 'content-type': 'application/json' } }))
    vi.stubGlobal('fetch', fetchMock)
    const inspections = () => fetchMock.mock.calls.filter(([url]) => String(url).includes('/scripts/import/repairs/preview'))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      const input = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
      await act(async () => {
        Object.defineProperty(input, 'files', { configurable: true, value: [new File(['zip'], 'first.zip'), new File(['zip'], 'second.zip')] })
        input.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await clickImportAction(container, 'Validate Only')
      await flushPromises()
      // second.zip is still validating; the first draft is not being consumed.
      expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      expect(inspections()).toHaveLength(1)
      await act(async () => finishSecond(executableEnterpriseResult(protectedDraft('second'))))
      await flushPromises()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it.each([false, true])('refreshes multi-lane TLS fidelity without losing sibling gates (sibling blocked: %s)', async siblingBlocked => {
    const originalReport = { promotion_status: 'blocked', blockers: ['legacy_tls_replacement at init[0]'] }
    const first = legacyTLSDraft('TLS lane', 'signed:tls')
    Object.assign(first.metadata.import.preserved, { fidelity_report: originalReport })
    const sibling = { ...legacyTLSDraft('Sibling', 'signed:sibling', { min_version: '1.2', max_version: '1.3' }),
      init: siblingBlocked ? [{ name: 'Sibling requirement', type: 'source_review', metadata: { execution_blocker: 'sibling_requirement' } }] : [],
      metadata: { import: { source: 'enterprise_script_archive', preserved: { server_import_attestation_v1: 'signed:sibling', fidelity_report: originalReport } } },
    }
    const repaired = legacyTLSDraft('TLS lane', 'signed:tls:updated', { min_version: '1.3', max_version: '1.3' })
    const refreshedReport = { promotion_status: 'promotable', blockers: [] }
    Object.assign(repaired.metadata.import.preserved, { fidelity_report: refreshedReport, replay_preflight: { valid: true, checks: [] } })
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(first, { scripts: [first, sibling], fidelity_report: originalReport }))
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => new Response(JSON.stringify(String(input).endsWith('/scripts/import/settings')
      ? { script: repaired, fidelity_report: refreshedReport, findings: [], readiness: { replay_ready: true, promotion_ready: true }, secret_binding_requirements: [] }
      : { error: 'not stubbed' }), { status: String(input).endsWith('/scripts/import/settings') ? 200 : 404, headers: { 'content-type': 'application/json' } }))
    vi.stubGlobal('fetch', fetchMock)
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'multi-lane.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      const issue = Array.from(container.querySelectorAll<HTMLButtonElement>('.lr-issue-row')).find(row => row.textContent?.includes('Choose supported TLS settings'))!
      await clickButton(issue)
      await clickButton(findButton(container, 'Edit Security, proxy & auth here')!)
      const minimum = container.querySelector<HTMLSelectElement>('[aria-label="HTTP: Minimum TLS version"]')!
      await act(async () => { minimum.value = '1.3'; minimum.dispatchEvent(new Event('change', { bubbles: true })) })
      await clickButton(findButton(container, 'Preview Security, proxy & auth changes')!)
      await clickButton(findButton(container, 'Apply Security, proxy & auth changes')!)
      await settle(() => container.textContent?.includes('Settings applied to the reviewed draft.') === true)
      expect(container.querySelector('.lr-tab-readiness')?.textContent).toContain('0 block replay')
      await clickButton(container.querySelector<HTMLButtonElement>('[aria-label="Review generated script Sibling"]')!)
      expect(container.querySelector('.lr-tab-readiness')?.textContent).toContain(siblingBlocked ? '1 blocks replay' : '0 block replay')
      if (siblingBlocked) expect(container.querySelector('.lr-issue-queue')?.textContent).toContain('sibling requirement')
      expect(originalReport.blockers).toEqual(['legacy_tls_replacement at init[0]'])
    } finally { vi.unstubAllGlobals() }
  })

  it.each([
    { name: 'refreshes the migration gate after a settings edit of the primary script', edited: 0, returned: true, blockedAfter: false },
    { name: 'keeps the migration gate when an older server returns no readiness', edited: 0, returned: false, blockedAfter: true },
    { name: 'keeps the archive migration gate after a settings edit of a secondary script', edited: 1, returned: true, blockedAfter: true },
  ])('$name', async ({ edited, returned, blockedAfter }) => {
    const readiness = (blocked: boolean) => ({ score_pct: blocked ? 50 : 100, blocked, summary: blocked ? 'Blocked.' : 'Ready.', blocking_statuses: blocked ? ['partial'] : [], blocking_settings: [], policy: { block_statuses: ['blocked', 'partial'] } })
    const section = (blocked: boolean) => ({ key: 'runtime_settings_migration_readiness', title: 'Migration Readiness', severity: blocked ? 'blocker' : 'info', summary: blocked ? 'Blocked.' : 'Ready.', items: [] })
    const lanes = [legacyTLSDraft('First lane', 'signed:first'), legacyTLSDraft('Second lane', 'signed:second')]
    const repaired = legacyTLSDraft(lanes[edited].name, `signed:${edited}:updated`, { min_version: '1.3', max_version: '1.3' })
    const base = executableEnterpriseResult(lanes[0])
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({ ...base, scripts: lanes, summary: { ...base.summary, migration_readiness: readiness(true) }, review_sections: [section(true)] })
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => new Response(JSON.stringify(String(input).endsWith('/scripts/import/settings')
      ? { script: repaired, findings: [], readiness: { replay_ready: true, promotion_ready: true }, secret_binding_requirements: [], ...(returned ? { migration_readiness: readiness(false), review_sections: [section(false)] } : {}) }
      : { error: 'not stubbed' }), { status: String(input).endsWith('/scripts/import/settings') ? 200 : 404, headers: { 'content-type': 'application/json' } })))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'gated.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      const gate = () => Array.from(container.querySelectorAll('.lr-issue-row')).some(row => row.textContent?.includes('Review runtime migration coverage'))
      expect(gate()).toBe(true)
      if (edited) await clickButton(container.querySelector<HTMLButtonElement>('[aria-label="Review generated script Second lane"]')!)
      await clickButton(Array.from(container.querySelectorAll<HTMLButtonElement>('.lr-issue-row')).find(row => row.textContent?.includes('Choose supported TLS settings'))!)
      await clickButton(findButton(container, 'Edit Security, proxy & auth here')!)
      const minimum = container.querySelector<HTMLSelectElement>('[aria-label="HTTP: Minimum TLS version"]')!
      await act(async () => { minimum.value = '1.3'; minimum.dispatchEvent(new Event('change', { bubbles: true })) })
      await clickButton(findButton(container, 'Preview Security, proxy & auth changes')!)
      await clickButton(findButton(container, 'Apply Security, proxy & auth changes')!)
      await settle(() => container.textContent?.includes('Settings applied to the reviewed draft.') === true)
      expect(gate()).toBe(blockedAfter)
    } finally { vi.unstubAllGlobals() }
  })

  it('saves a validated draft with an applied guided TLS repair without converting the archive again', async () => {
    const repairs = stubTLSRepairEndpoints()
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(legacyTLSDraft('TLS archive'), {
      parameterization: {
        suggestions: [{ id: 'pz_home', kind: 'data_param', var_name: 'home', replacement: '{{var.home}}', confidence: 0.6, rule_id: 'test.home', rationale: 'Optional', auto_apply: false, high_risk: false, pre_applied: false }],
        summary: { total: 1, by_kind: { data_param: 1 }, auto_apply_count: 0, review_count: 1, high_risk_count: 0, pre_applied_count: 0 },
      },
    }))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'tls.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      expect(repairs.applies()).toHaveLength(1)

      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()

      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      const [saved] = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts
      expect(attestationOf(saved)).toBe(repairedTLSToken('TLS archive'))
      expect(saved.config.http.tls).toEqual({ min_version: '1.2', max_version: '1.3' })
      expect(saved.project_id).toBe('project-1')
      expect(container.textContent).toContain('Saved 1 script to the library')
      expect(container.textContent).not.toContain('Converted and saved')
      expect(container.textContent).not.toContain('Review parameterization suggestions')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('Save draft and open in Visual Editor saves the repaired draft and then opens it', async () => {
    stubTLSRepairEndpoints()
    const onEdit = vi.fn()
    const onImported = vi.fn()
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(legacyTLSDraft('TLS editor archive')))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} onImported={onImported} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'tls-editor.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save draft and open in Visual Editor')!)
      await flushPromises()

      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(attestationOf(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts[0])).toBe(repairedTLSToken('TLS editor archive'))
      expect(onImported).toHaveBeenCalledTimes(1)
      expect(onImported.mock.calls[0][0]).toEqual(expect.objectContaining({ scripts: [expect.objectContaining({ name: 'TLS editor archive' })] }))
      // Without stayInImportReview the host leaves the import for the editor.
      expect(onImported.mock.calls[0][0].stayInImportReview).toBeUndefined()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('keeps a repaired archive in the atomic batch with the other validated archives', async () => {
    stubTLSRepairEndpoints()
    const ready = { name: 'Ready archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    const readyFile = new File(['zip'], 'ready.zip', { type: 'application/zip' })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(file.name === 'repaired.zip' ? legacyTLSDraft('Repaired archive') : ready))
    apiMock.importEnterpriseArchive.mockImplementation(async () => executableEnterpriseResult(ready))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'repaired.zip', { type: 'application/zip' }), readyFile])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()

      // Only the unchanged archive is converted again.
      expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
      expect(apiMock.importEnterpriseArchive.mock.calls[0][0]).toBe(readyFile)
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      const scripts = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts
      expect(scripts.map((script: { name: string }) => script.name)).toEqual(['Repaired archive', 'Ready archive'])
      expect(attestationOf(scripts[0])).toBe(repairedTLSToken('Repaired archive'))
      expect(scripts[0].config.http.tls).toEqual({ min_version: '1.2', max_version: '1.3' })
      expect(container.textContent).toContain('Converted and saved 2 scripts to the library')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  // A deferred atomic save, answered by finishSave(), so its busy label shows.
  const deferEnterpriseArchiveSave = () => {
    let finishSave: () => void = () => {}
    apiMock.saveEnterpriseArchiveImport.mockImplementationOnce((payload: { scripts: Array<{ name: string }> }) => new Promise(resolve => {
      finishSave = () => resolve({ scripts: payload.scripts.map((script, index) => ({ id: `deferred-${index}`, name: script.name, protocol: 'http', version: '1.0.0', created_at: '2026-10-10T00:00:00Z', script })), count: payload.scripts.length })
    }))
    return () => finishSave()
  }
  const CONVERTS_VALIDATED_ARCHIVE = 'Convert the validated archive to save the generated script.'
  const SAVES_REVIEWED_DRAFT = 'Save the reviewed draft, with the repairs applied here, to the script library.'

  it('words a repaired draft\'s review as saving it as reviewed, and an unchanged one\'s as converting it', async () => {
    stubTLSRepairEndpoints()
    const ready = { name: 'Ready archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(file.name === 'repaired.zip' ? legacyTLSDraft('Repaired archive') : ready))
    apiMock.importEnterpriseArchive.mockImplementation(async () => executableEnterpriseResult(ready))
    const finishSave = deferEnterpriseArchiveSave()
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'ready.zip', { type: 'application/zip' }), new File(['zip'], 'repaired.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate 2 Scripts')
      // Unchanged, a validated draft is converted when it is saved.
      await selectQueueItem(container, 'ready.zip')
      expect(container.textContent).toContain(CONVERTS_VALIDATED_ARCHIVE)
      await selectQueueItem(container, 'repaired.zip')
      await applyGuidedTLSRepair(container)
      expect(container.textContent).toContain(SAVES_REVIEWED_DRAFT)
      expect(container.textContent).not.toContain(CONVERTS_VALIDATED_ARCHIVE)
      await selectQueueItem(container, 'ready.zip')
      expect(container.textContent).toContain(CONVERTS_VALIDATED_ARCHIVE)

      // The unchanged archive is converted as the batch saves.
      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()
      expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(container.querySelector('.lr-import-action-buttons')?.textContent).toContain('Converting and saving…')
      await act(async () => { finishSave() })
      await flushPromises()
      expect(container.textContent).toContain('Converted and saved 2 scripts to the library')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('says a batch of repaired drafts is saving, not converting, while it saves', async () => {
    stubTLSRepairEndpoints()
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(legacyTLSDraft(file.name === 'first.zip' ? 'First archive' : 'Second archive')))
    const finishSave = deferEnterpriseArchiveSave()
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'first.zip', { type: 'application/zip' }), new File(['zip'], 'second.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate 2 Scripts')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'second.zip')
      await applyGuidedTLSRepair(container)
      expect(container.textContent).toContain(SAVES_REVIEWED_DRAFT)

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      // Both are saved as reviewed: nothing is converted, and the busy save says so.
      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      const setupActions = container.querySelector('.lr-import-action-buttons')
      expect(setupActions?.textContent).toContain('Saving…')
      expect(setupActions?.textContent).not.toContain('Converting')
      await act(async () => { finishSave() })
      await flushPromises()
      expect(container.textContent).toContain('Saved 2 scripts to the library')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('saves two same-named archives under the names their reviews showed after the second is repaired', async () => {
    // The repair route names the repaired draft as detected ("Checkout"), not
    // as this batch named its archive ("Checkout_2").
    stubTLSRepairEndpoints()
    const ready = { name: 'Checkout', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    const firstFile = new File(['zip'], 'first.zip', { type: 'application/zip' })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(file.name === 'second.zip' ? legacyTLSDraft('Checkout') : ready))
    apiMock.importEnterpriseArchive.mockImplementation(async () => executableEnterpriseResult(ready))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [firstFile, new File(['zip'], 'second.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate 2 Scripts')
      await selectQueueItem(container, 'second.zip')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()

      // Only the unchanged archive converts again, and keeps its own name.
      expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
      expect(apiMock.importEnterpriseArchive.mock.calls[0][0]).toBe(firstFile)
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      const scripts = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts as Array<{ name: string; metadata?: { import?: { preserved?: Record<string, unknown> } } }>
      expect(scripts.map(script => [script.name, attestationOf(script) ?? null])).toEqual(expect.arrayContaining([
        ['Checkout', null],
        ['Checkout_2', repairedTLSToken('Checkout')],
      ]))
      expect(scripts).toHaveLength(2)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('counts the same issues on every surface with or without the inspection, in validation and conversion mode', async () => {
    // Two TLS gates block replay; the late and the absent value are warnings;
    // the text-check warning and the runtime difference are review notes. The
    // covered TLS warnings and the sections the queue leaves out count nowhere.
    const counts = {
      line: '2 block replay · 2 warnings · 2 review notes',
      badges: { overview: '6', credentials: '', data: '2', preserved: '3', dsl: '', source: '' },
      stepper: ' · 2 blocking',
      categories: ['Missing values & correlations 2 issues', 'Transport & runtime 3 issues', 'Review decisions 1 issue'],
    }
    for (const inspect of ['answer', 'fail'] as const) {
      const repairs = stubReadinessRepairEndpoints({ inspect })
      apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(readinessArchiveResult(readinessDraft('Readiness archive')))
      apiMock.importEnterpriseArchive.mockResolvedValueOnce(readinessArchiveResult(readinessDraft('Readiness archive', 'protected:Readiness archive:converted'), {
        // A script changed in APEX since its last import holds the converted draft for review.
        existing_scripts: [{ script_id: 'earlier', name: 'Readiness archive', updated_at: '2026-10-15T10:00:00Z', matches: 1, same_source: true, edited_since_import: true }],
      }))
      try {
        await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
        await flushPromises()
        await addArchiveFiles(container, [new File(['zip'], 'readiness.zip', { type: 'application/zip' })])
        await clickImportAction(container, 'Validate Only')
        await settle(() => repairs.inspections().length === 1 && !container.textContent?.includes('Checking repair requirements'))
        expect({ inspect, mode: 'validation', ...importReadinessCounts(container) }).toEqual({ inspect, mode: 'validation', ...counts })
        const queue = Array.from(container.querySelectorAll('.lr-issue-row-title')).map(row => row.textContent || '')
        expect(queue.filter(title => title.includes('C_StoreId'))).toEqual([expect.stringMatching(/^Check producer order: C_StoreId/)])
        expect(queue.some(title => title.startsWith('Missing value: C_StoreId'))).toBe(false)
        expect(queue.some(title => title === 'Choose supported TLS settings')).toBe(false)

        await clickButton(findButton(container, 'Save draft')!)
        await flushPromises()
        expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
        expect(apiMock.saveEnterpriseArchiveImport).not.toHaveBeenCalled()
        await settle(() => repairs.inspections().length === 2 && !container.textContent?.includes('Checking repair requirements'))
        expect({ inspect, mode: 'conversion', ...importReadinessCounts(container) }).toEqual({ inspect, mode: 'conversion', ...counts })
      } finally {
        vi.unstubAllGlobals()
        await act(async () => root.unmount())
        root = createRoot(container)
        apiMock.importEnterpriseArchive.mockClear()
      }
    }
  })

  it('reads "Checking…" on every count while the protected draft is inspected', async () => {
    const repairs = stubReadinessRepairEndpoints({ inspect: 'pending' })
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(readinessArchiveResult(readinessDraft('Pending archive')))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'pending.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await settle(() => repairs.inspections().length === 1)
      expect(importReadinessCounts(container)).toEqual({
        line: 'Checking repair requirements…',
        badges: { overview: '…', credentials: '…', data: '…', preserved: '…', dsl: '', source: '' },
        stepper: ' · checking',
        categories: ['Missing values & correlations Checking…', 'Transport & runtime Checking…', 'Review decisions Checking…'],
      })
      expect(container.querySelector('#lr-validation-review-tab-overview')?.getAttribute('aria-label')).toBe('Review, checking issues')
      expect(Array.from(container.querySelectorAll('.lr-issue-workspace option')).map(option => option.textContent).slice(0, 4)).toEqual(['All unresolved', 'Blockers', 'Warnings', 'Review notes'])
      await clickButton(findButton(container, 'Data & parameters')!)
      expect(container.querySelector('.import-review-navigation p')?.textContent).toBe('Checking repair requirements…')

      await act(async () => repairs.release())
      await settle(() => !container.textContent?.includes('Checking repair requirements'))
      expect(container.querySelector('.import-review-navigation p')?.textContent).toBe('2 unresolved grouped replay issues in missing values & correlations.')
      expect(importReadinessCounts(container).line).toBe('2 block replay · 2 warnings · 2 review notes')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('clears both TLS blockers with one repair, leaves no TLS note and stops calling the archive a blocker', async () => {
    const repairs = stubReadinessRepairEndpoints()
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(readinessArchiveResult(readinessDraft('Repaired readiness')))
    const chip = () => container.querySelector('.lr-file-row-meta')?.textContent || ''
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'repaired-readiness.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await settle(() => repairs.inspections().length === 1 && !container.textContent?.includes('Checking repair requirements'))
      expect(chip()).toContain('Blocker')
      expect(importReadinessCounts(container).line).toBe('2 block replay · 2 warnings · 2 review notes')

      await applyGuidedTLSRepair(container)

      expect(repairs.applies()).toHaveLength(1)
      // The apply response is the repaired candidate's inspection: it is not inspected again.
      expect(repairs.inspections()).toHaveLength(1)
      expect(importReadinessCounts(container)).toEqual({
        line: '0 block replay · 2 warnings · 2 review notes',
        badges: { overview: '4', credentials: '', data: '2', preserved: '1', dsl: '', source: '' },
        stepper: ' · 2 warnings',
        categories: ['Missing values & correlations 2 issues', 'Transport & runtime 1 issue', 'Review decisions 1 issue'],
      })
      expect(container.querySelector('.lr-repair-announcement')?.textContent).toBe('Repair applied. 0 block replay · 2 warnings · 2 review notes.')
      expect(Array.from(container.querySelectorAll('.lr-issue-row-title')).some(row => row.textContent?.startsWith('Choose supported TLS settings'))).toBe(false)
      expect(chip()).not.toContain('Blocker')
      expect(chip()).toContain('Needs review')
      expect(container.textContent).toContain('Imported — ready for review. Target replay is not verified.')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('blocks replay on an imported database driver the build cannot run', async () => {
    const script = { name: 'Orders', version: '1.0.0', protocol: 'database', config: { base_url: '', database: { driver: 'odbc', dsn: 'DSN=orders' } }, actions: [{ name: 'Query', type: 'db_query', target: 'SELECT 1' }] }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script, { warnings: ['config.database.driver "odbc" is not included in this build; choose postgres or sqlite before replay.'] }))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    await addArchiveFiles(container, [new File(['zip'], 'orders.zip', { type: 'application/zip' })])
    await clickImportAction(container, 'Validate Only')
    await flushPromises()

    expect(importReadinessCounts(container).line).toBe('1 blocks replay · 0 warnings · 0 review notes')
    expect(Array.from(container.querySelectorAll('.lr-issue-row')).map(row => [row.querySelector('.lr-issue-row-title')?.textContent, row.querySelector('.import-issue-severity-tag')?.textContent])).toEqual([['Choose a supported database driver', 'Blocker']])
    expect(container.textContent).toContain('Imported — repairs needed before replay.')
    expect(container.textContent).toContain('resolve blockers first')
  })

  it('holds a database import routed review only by its driver until the driver is one this build runs', async () => {
    const detected = { canonical_source_protocol: 'database', apexload_protocol: 'database', import_mode: 'review_only', confidence: 'high', review_reason: 'database_driver_not_in_build' }
    for (const [driver, gated] of [['odbc', true], ['postgres', false]] as const) {
      const script = { name: 'Orders', version: '1.0.0', protocol: 'database', config: { base_url: '', database: { driver, dsn: 'DSN=orders' } }, actions: [{ name: 'Query', type: 'db_query', target: 'SELECT 1' }] }
      apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script, { detected_protocol: detected }))
      await act(async () => root.render(<EnterpriseArchiveImport key={driver} projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], `orders-${driver}.zip`, { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await flushPromises()

      const gatedSave = findButton(container, 'Save draft — change the database driver first')
      expect(Boolean(gatedSave), driver).toBe(gated)
      if (gated) {
        expect(gatedSave!.disabled).toBe(true)
        expect(container.textContent).toContain('This build runs only postgres and sqlite database drivers.')
        expect(container.textContent).not.toContain('Generate the required protocol review artifact')
      } else {
        expect(container.textContent).not.toContain('Execution blocked')
        expect(findButton(container, 'Save review artifact instead')).toBeFalsy()
      }
    }
  })

  it('lists an archive fidelity sentence as a warning that blocks neither replay, the save nor the queue', async () => {
    // The converter's sentence for a response contributor after the last
    // request. The server holds promotion and load-test launch for it; a
    // debug start is not refused.
    const trailing = 'One or more response contributors or one-shot headers occur after the final request and cannot be bound faithfully.'
    const script = { name: 'Trailing archive', version: '1.0.0', protocol: 'http', config: { base_url: 'https://example.test' }, actions: [{ name: 'Home', type: 'GET', method: 'GET', target: '/home' }] }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script, { fidelity_report: { promotion_status: 'blocked', blockers: [trailing] } }))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    await addArchiveFiles(container, [new File(['zip'], 'trailing.zip', { type: 'application/zip' })])
    await clickImportAction(container, 'Validate Only')
    await flushPromises()

    expect(importReadinessCounts(container).line).toBe('0 block replay · 1 warning · 0 review notes')
    expect(importReadinessCounts(container).stepper).toBe(' · 1 warning')
    expect(Array.from(container.querySelectorAll('.lr-issue-row')).map(row => [row.querySelector('.lr-issue-row-title')?.textContent, row.querySelector('.import-issue-severity-tag')?.textContent])).toEqual([['Review import requirement', 'Warning']])
    expect(container.textContent).toContain('Imported — ready for review. Target replay is not verified.')
    expect(container.textContent).not.toContain('repairs needed before replay')
    expect(container.textContent).not.toContain('resolve blockers first')
    expect(container.textContent).not.toContain('execution blocked')
    const chip = container.querySelector('.lr-file-row-meta')?.textContent || ''
    expect(chip).not.toContain('Blocker')
    expect(chip).toContain('Needs review')
  })

  it('counts a protocol configuration reference the stamped preflight blocks on as one configuration blocker, as the editor does', async () => {
    // An imported web_set_user leaves its user in the auth settings, where
    // replay never interpolates it; the import stamps no step for it.
    const script = {
      name: 'Configured archive', version: '1.0.0', protocol: 'http',
      config: { base_url: 'https://example.test', http: { auth: { type: 'basic', username: '{{var.pUser}}' } } },
      parameters: [{ name: 'pUser', type: 'list', values: ['perf_user_01'], update: 'once' }],
      actions: [{ name: 'Home', type: 'GET', method: 'GET', target: '/home' }],
    }
    const preflight = {
      valid: false, action_count: 1, expected_action_count: 1, data_source_count: 0, parameter_count: 1,
      missing_variables: ['pUser'], blocking_variables: ['pUser'], config_blocking_variables: ['pUser'],
      checks: [{ id: 'variables', label: 'Variable readiness', status: 'fail', detail: 'Unresolved: pUser' }],
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult({ ...script, metadata: { import: { source: 'enterprise_script_archive', preserved: { replay_preflight: preflight } } } }))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    await addArchiveFiles(container, [new File(['zip'], 'configured.zip', { type: 'application/zip' })])
    await clickImportAction(container, 'Validate Only')
    await flushPromises()

    expect(importReadinessCounts(container).line).toBe('1 blocks replay · 0 warnings · 0 review notes')
    expect(Array.from(container.querySelectorAll('.lr-issue-row')).map(row => [row.querySelector('.lr-issue-row-title')?.textContent, row.querySelector('.import-issue-severity-tag')?.textContent])).toEqual([['Replace configuration reference: pUser', 'Blocker']])
    expect(container.textContent).toContain('Imported — repairs needed before replay.')
    // Worded as the configuration change it needs, never as a generic prerequisite.
    expect(container.textContent).not.toContain('Review execution prerequisites')
    expect(container.querySelector('.lr-file-row-meta')?.textContent || '').toContain('Blocker')
  })

  it('reads replay readiness from the inspected candidate\'s restamped preflight, not the draft\'s stale stamp', async () => {
    // The draft's stamp predates a runtime-settings change: it refused the
    // draft for a validation issue or a configuration reference that the
    // change cleared. The inspection answers for the changed candidate, with
    // the preflight the server restamped for it.
    const preflight = (extra: Record<string, unknown>) => ({ action_count: 1, expected_action_count: 1, data_source_count: 0, parameter_count: 0, ...extra })
    const passed = preflight({ valid: true, config_blocking_variables: [], checks: [{ id: 'validation', label: 'Script validation', status: 'pass' }] })
    const stale = {
      validation: preflight({ valid: false, issues: ['config.http.proxy.url must be an absolute URL'], checks: [{ id: 'validation', label: 'Script validation', status: 'fail', detail: '1 validation issue' }] }),
      configuration: preflight({ valid: false, blocking_variables: ['c_proxy'], config_blocking_variables: ['c_proxy'], checks: [{ id: 'variables', label: 'Variable readiness', status: 'fail', detail: 'Unresolved: c_proxy' }] }),
    }
    const draft = (name: string, stamp: Record<string, unknown>) => ({
      name, version: '1.0.0', protocol: 'http', config: { base_url: 'https://example.test' },
      actions: [{ name: 'Home', type: 'GET', method: 'GET', target: '/home' }],
      metadata: { import: { source: 'enterprise_script_archive', preserved: { server_import_attestation_v1: `protected:${name}`, replay_preflight: stamp } } },
    })
    for (const [cause, stamp] of Object.entries(stale)) {
      const name = `Stale ${cause}`
      const fetchMock = vi.fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>(async () => new Response(JSON.stringify({
        candidate_id: `protected:${name}`, revision: `protected:${name}`, before: draft(name, stamp), script: draft(name, passed), findings: [],
        readiness: { replay_ready: true, promotion_ready: true, blocking_codes: [], validation_issues: [] },
        secret_binding_requirements: [], fidelity_report: { promotion_status: 'promotable', blockers: [] }, expires_at: '2099-09-19T00:00:00Z',
      }), { status: 200, headers: { 'content-type': 'application/json' } }))
      vi.stubGlobal('fetch', fetchMock)
      apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(draft(name, stamp)))
      try {
        await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
        await flushPromises()
        await addArchiveFiles(container, [new File(['zip'], 'stale.zip', { type: 'application/zip' })])
        await clickImportAction(container, 'Validate Only')
        await settle(() => fetchMock.mock.calls.filter(([input]) => !String(input).includes('/scripts/import/settings/fields')).length === 1 && !container.textContent?.includes('Checking repair requirements'))
        expect({ cause, line: importReadinessCounts(container).line }).toEqual({ cause, line: '0 block replay · 0 warnings · 0 review notes' })
        expect(container.querySelectorAll('.lr-issue-row')).toHaveLength(0)
        expect(container.textContent).toContain('Imported — ready for review. Target replay is not verified.')
        expect(container.textContent).not.toContain('Review execution prerequisites')
        expect(container.textContent).not.toContain('Replace configuration reference')
        expect(findButton(container, 'Save draft — execution blocked')).toBeUndefined()
      } finally {
        vi.unstubAllGlobals()
        await act(async () => root.unmount())
        root = createRoot(container)
      }
    }
  })

  it('previews and applies a proxy secret binding the inspection resolves as passing, whatever the restamped preflight cannot resolve', async () => {
    const name = 'Proxy archive'
    // The restamped preflight has no project resolver, so it lists the bound
    // project secret as missing; the resolver-backed readiness has no
    // unresolved binding and omits the count.
    const draft = (token: string, repaired: boolean) => ({
      name, version: '1.0.0', protocol: 'http',
      config: { base_url: 'https://example.test', http: { proxy_mode: 'custom', proxy: { url: 'http://proxy.example.test:8080', password: repaired ? '{{secret.proxy_pw}}' : '{{secret.ENTERPRISE_PROXY_PASSWORD}}' } } },
      init: [{ name: 'Proxy settings', type: 'source_review', target: '', metadata: repaired ? { source_file: 'vuser_init.c', source_line: 4 } : { source_file: 'vuser_init.c', source_line: 4, execution_blocker: 'encrypted_proxy_password' } }],
      actions: [{ name: 'Home', type: 'GET', method: 'GET', target: '/home' }],
      metadata: { import: { source: 'enterprise_script_archive', preserved: {
        server_import_attestation_v1: token,
        // Unrepaired, the server restamps the inspected candidate with the
        // project resolver: the Custom proxy's secret is unbound.
        replay_preflight: repaired
          ? { valid: true, action_count: 2, expected_action_count: 2, data_source_count: 0, parameter_count: 0, required_secrets: ['proxy_pw'], missing_secrets: ['proxy_pw'], checks: [{ id: 'secrets', label: 'Secret bindings', status: 'warn' }] }
          : { valid: true, action_count: 2, expected_action_count: 2, data_source_count: 0, parameter_count: 0, required_secrets: ['ENTERPRISE_PROXY_PASSWORD'], missing_secrets: ['ENTERPRISE_PROXY_PASSWORD'], checks: [{ id: 'secrets', label: 'Secret bindings', status: 'warn' }] },
      } } },
    })
    const fetchMock = vi.fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>(async (input, init) => {
      const body = JSON.parse(String(init?.body || '{}')) as { candidate_id: string; operation: { type: string } }
      const applying = String(input).endsWith('/apply')
      const repaired = body.operation.type === 'replace_proxy_secret' || body.candidate_id.endsWith(':repaired')
      const candidate = applying || body.candidate_id.endsWith(':repaired') ? `protected:${name}:repaired` : body.candidate_id
      return new Response(JSON.stringify({
        candidate_id: candidate, revision: candidate, before: draft(body.candidate_id, false), script: draft(candidate, repaired),
        findings: repaired ? [] : [{ code: 'encrypted_proxy_password', action_path: 'init[0]', source_ref: 'vuser_init.c:4', gate: 'execution', detail: '' }],
        // Unrepaired, the Custom proxy's secret is unbound: that blocks, not
        // the encrypted password call-out (stamped as an older import did).
        readiness: repaired ? { replay_ready: true, promotion_ready: true } : { replay_ready: false, promotion_ready: false, unresolved_bindings: 1 },
        secret_binding_requirements: [], fidelity_report: { promotion_status: repaired ? 'promotable' : 'blocked', blockers: [] }, expires_at: '2099-09-19T00:00:00Z',
      }), { status: 200, headers: { 'content-type': 'application/json' } })
    })
    vi.stubGlobal('fetch', fetchMock)
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(draft(`protected:${name}`, false)))
    const checking = () => container.textContent?.includes('Checking repair requirements') === true
    const proxyIssue = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.lr-issue-row')).find(row => row.textContent?.includes('Replace encrypted proxy password'))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'proxy.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await settle(() => Boolean(proxyIssue()) && !checking())
      expect(importReadinessCounts(container).line).toBe('1 blocks replay · 1 warning · 0 review notes')
      expect(proxyIssue()?.querySelector('.import-issue-severity-tag.warning')).not.toBeNull()
      // Once the inspection answers, the blocker keeps the proxy wording.
      expect(container.textContent).toContain('Custom proxy credential not bound')
      expect(container.textContent).not.toContain('Configure unresolved credential bindings')
      await clickButton(proxyIssue()!)
      const input = container.querySelector<HTMLTextAreaElement>('[aria-label="Repair value"]')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(input, 'proxy_pw')
        input.dispatchEvent(new Event('input', { bubbles: true }))
      })
      await clickButton(findButton(container, 'Preview repair')!)
      await settle(() => Boolean(findButton(container, 'Apply reviewed repair')))
      const outcome = Array.from(container.querySelectorAll('.lr-repair-preview-outcome > div')).map(item => `${item.querySelector('span')?.textContent}: ${item.querySelector('strong')?.textContent}`)
      expect(outcome).toEqual(['Replay checks: Passed', 'Blocking issues: 0', 'Credential requirements: 0'])

      await clickButton(findButton(container, 'Apply reviewed repair')!)
      await settle(() => container.textContent?.includes('Repair applied.') === true && !checking())
      expect(importReadinessCounts(container).line).toBe('0 block replay · 0 warnings · 0 review notes')
      expect(container.textContent).not.toContain('Configure unresolved credential bindings')
      expect(container.textContent).toContain('Imported — ready for review. Target replay is not verified.')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('applies parameterization during validation and saves that draft without converting again', async () => {
    const script = { name: 'Validated parameters', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Get Order', type: 'request', method: 'GET', target: '/orders?customer_id=42' }] }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script, {
      parameterization: {
        suggestions: [{
          id: 'pz_enterprise_customer', kind: 'data_param', var_name: 'customer_id', replacement: '{{var.customer_id}}', sample_value: '42',
          confidence: 0.9, rule_id: 'test.enterprise.customer', rationale: 'Customer identifier should vary by virtual user', auto_apply: true, high_risk: false,
          locations: [{ section: 'actions', action_index: 0, action_name: 'Get Order', field: 'target' }],
        }],
        summary: { total: 1, by_kind: { data_param: 1 }, auto_apply_count: 1, review_count: 0, high_risk_count: 0, pre_applied_count: 0 },
      },
    }))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    await addArchiveFiles(container, [new File(['zip'], 'validated-parameters.zip', { type: 'application/zip' })])
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Data & parameters')!)
    await clickButton(findButton(container, 'Preview parameter changes')!)
    await clickButton(findButton(container, 'Apply reviewed parameter changes')!)
    await flushPromises()
    expect(apiMock.applyImportParameterization).toHaveBeenCalledWith(expect.objectContaining({ selected_ids: ['pz_enterprise_customer'] }))

    await clickButton(findButton(container, 'Save draft')!)
    await flushPromises()

    expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      actions: [expect.objectContaining({ target: '/orders?customer_id={{var.customer_id}}' })],
    }), 'project-1', undefined)
  })

  it('keeps shared values applied during validation when saving', async () => {
    const script = { name: 'Shared values draft', version: '1.0.0', protocol: 'http', config: { base_url: 'https://stage.example.test' }, actions: [{ name: 'Home', type: 'request', method: 'GET', target: '/home' }] }
    const updated = { ...script, config: { base_url: 'https://perf.example.test' } }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script, {
      shared_values: {
        candidates: [{ id: 'sv_base', kind: 'existing_parameter', name: 'base_url', current_value: 'https://stage.example.test', occurrence_count: 1, script_names: [script.name], rationale: 'Defined once per script.', targets_base_url: true }],
        summary: { total: 1, by_kind: { existing_parameter: 1 }, credential_count: 0, multi_script_count: 0 },
      },
    }))
    apiMock.applyImportSharedValues.mockResolvedValueOnce({ scripts: [updated], diffs: [], applied_count: 1 })
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    await addArchiveFiles(container, [new File(['zip'], 'shared-values.zip', { type: 'application/zip' })])
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Data & parameters')!)
    const value = container.querySelector<HTMLInputElement>('#shared-value-sv_base')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(value, 'https://perf.example.test')
      value.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await clickButton(findButton(container, 'Preview substitutions')!)
    await clickButton(findButton(container, 'Apply reviewed substitutions')!)
    await flushPromises()
    expect(apiMock.applyImportSharedValues).toHaveBeenCalledWith(expect.objectContaining({ values: { sv_base: 'https://perf.example.test' } }))

    await clickButton(findButton(container, 'Save draft')!)
    await flushPromises()

    expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts).toEqual([{ ...updated, project_id: 'project-1' }])
  })

  // A reviewed draft keeps the match it was refused for, so saving again is
  // refused again until its own row is resolved; a fresh conversion is matched
  // anew by the next save.
  it.each([
    { staleReviewed: true, kept: 'Nothing was saved. Another archive in this batch must be resolved first (see its row), then save again to keep this reviewed draft.', fresh: 'Nothing was saved. Another archive in this batch must be resolved first (see its row), then save again to save this archive.' },
    { staleReviewed: false, kept: 'Another draft in this batch could not be saved, so nothing was saved. Save again to keep this reviewed draft.', fresh: undefined },
  ])('tells the other archives of a batch refused for a stale script to update when saving again can pass (stale draft reviewed: $staleReviewed)', async ({ staleReviewed, kept, fresh }) => {
    stubTLSRepairEndpoints()
    const match = { script_id: 'earlier-stale', name: 'Stale archive', updated_at: '2026-10-15T10:00:00Z', content_digest: 'digest-stale', matches: 1, same_source: true, edited_since_import: false }
    const freshDraft = { name: 'Fresh archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    const staleDraft = () => executableEnterpriseResult(staleReviewed ? legacyTLSDraft('Stale archive') : { ...freshDraft, name: 'Stale archive' }, { existing_scripts: [match] })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => file.name === 'stale.zip' ? staleDraft()
      : executableEnterpriseResult(file.name === 'kept.zip' ? legacyTLSDraft('Kept archive') : freshDraft))
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => file.name === 'stale.zip' ? staleDraft() : executableEnterpriseResult(freshDraft))
    apiMock.saveEnterpriseArchiveImport.mockRejectedValueOnce(new ApiError('script 1: the script to update changed after review; inspect the source again', 409, {
      error: 'script 1: the script to update changed after review; inspect the source again', code: 'import_update_target_stale',
    }))
    const names = staleReviewed ? ['stale.zip', 'kept.zip', 'fresh.zip'] : ['stale.zip', 'kept.zip']
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, names.map(name => new File(['zip'], name, { type: 'application/zip' })))
      await clickImportAction(container, 'Validate Only')
      if (staleReviewed) await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'kept.zip')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].update_targets?.filter(Boolean)).toEqual([{ script_id: 'earlier-stale', expected_updated_at: '2026-10-15T10:00:00Z', expected_content_digest: 'digest-stale' }])
      const notices = () => Array.from(container.querySelectorAll('.settings-notice')).map(element => element.textContent || '')
      await selectQueueItem(container, 'kept.zip')
      expect(notices()).toContain(kept)
      if (fresh) {
        await selectQueueItem(container, 'fresh.zip')
        expect(notices()).toContain(fresh)
        expect(notices().join(' ')).not.toContain('could not be saved, so nothing was saved. Save again')
      }
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('drops a save refused for a stale script to update, and saves the repaired draft as a copy once chosen', async () => {
    stubTLSRepairEndpoints()
    const match = { script_id: 'earlier-login', name: 'Login', updated_at: '2026-10-15T10:00:00Z', content_digest: 'digest-login', matches: 1, same_source: true, edited_since_import: false }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(executableEnterpriseResult(legacyTLSDraft('Login'), { existing_scripts: [match] }))
    // The script to update changed in APEX after this review.
    const stale = () => new ApiError('script 1: the script to update changed after review; inspect the source again', 409, {
      error: 'script 1: the script to update changed after review; inspect the source again', code: 'import_update_target_stale', script_index: 0,
    })
    apiMock.saveEnterpriseArchiveImport.mockRejectedValueOnce(stale()).mockRejectedValueOnce(stale())
    const updateTarget = { script_id: 'earlier-login', expected_updated_at: '2026-10-15T10:00:00Z', expected_content_digest: 'digest-login' }
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'login.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      const first = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0]
      expect(first.update_targets).toEqual([updateTarget])
      // A refusal, not a lost response: nothing is kept to reconcile.
      expect(container.textContent).toContain('The script imported before that this save updates changed after this review, so nothing was saved.')
      // A repaired draft is refreshed only by its archive's own Validate again,
      // which discards its repairs; a copy keeps them.
      expect(container.textContent).toContain('Under Imported before, choose Create a copy to keep the repairs, or choose Validate again on this archive (its repairs are discarded) to refresh the match, then save.')
      expect(container.querySelector('button[aria-label="Validate again: login.zip"]')).not.toBeNull()
      expect(container.textContent).not.toContain('could not confirm')
      expect(container.textContent).not.toContain('Convert again')

      // The repaired draft is kept: saving it unchanged is a new request,
      // refused the same way, never the first one resent.
      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      const second = apiMock.saveEnterpriseArchiveImport.mock.calls[1][0]
      expect(second.update_targets).toEqual([updateTarget])
      expect(second.operation_id).not.toBe(first.operation_id)
      expect(container.textContent).not.toContain('could not confirm')

      const choice = container.querySelector<HTMLSelectElement>('section[aria-label="Imported before"] select')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(choice, 'copy')
        choice.dispatchEvent(new Event('change', { bubbles: true }))
      })
      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(3)
      const copy = apiMock.saveEnterpriseArchiveImport.mock.calls[2][0]
      expect(copy.update_targets).toBeUndefined()
      // The repaired candidate, not a fresh conversion.
      expect(copy.scripts[0].metadata.import.preserved.server_import_attestation_v1).toBe(repairedTLSToken('Login'))
      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  // An unconfirmed save may have committed, and only that same operation lets
  // the server's receipt say so. Built anew from a changed re-import choice,
  // it could save the archive a second time.
  it('resends an unconfirmed save as it was sent after the re-import choice changes, and says why', async () => {
    stubTLSRepairEndpoints()
    const match = { script_id: 'earlier-login', name: 'Login', updated_at: '2026-10-15T10:00:00Z', content_digest: 'digest-login', matches: 1, same_source: true, edited_since_import: false }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(executableEnterpriseResult(legacyTLSDraft('Login'), { existing_scripts: [match] }))
    apiMock.saveEnterpriseArchiveImport
      .mockRejectedValueOnce(new ApiError('response interrupted', 500))
      .mockRejectedValueOnce(new ApiError('receipt still finalizing', 500))
      .mockRejectedValueOnce(new ApiError('response interrupted', 500))
      .mockRejectedValueOnce(new ApiError('receipt still finalizing', 500))
    const updateTarget = { script_id: 'earlier-login', expected_updated_at: '2026-10-15T10:00:00Z', expected_content_digest: 'digest-login' }
    // The resend is the earlier save itself: if it was not saved, it updates Login now.
    const resendNotice = 'APEX has not confirmed the earlier save of this archive. Save resends that save unchanged: if it was not saved, it is saved now with the re-import choice it was sent with, which updates Login as a new version. The re-import choice changed since applies only if APEX refuses that resend.'
    const choice = () => container.querySelector<HTMLSelectElement>('section[aria-label="Imported before"] select')!
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'login.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      const unconfirmed = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0]
      expect(unconfirmed.update_targets).toEqual([updateTarget])
      expect(container.textContent).toContain('APEX could not confirm the atomic batch save.')
      // Nothing was chosen since, so there is nothing to explain.
      expect(container.textContent).not.toContain(resendNotice)

      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(choice(), 'copy')
        choice().dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(container.textContent).toContain(resendNotice)

      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(4)
      // The earlier save resent exactly: its operation, scripts and update
      // target, not the copy chosen since.
      for (const [resent] of apiMock.saveEnterpriseArchiveImport.mock.calls.slice(2)) {
        expect(resent.operation_id).toBe(unconfirmed.operation_id)
        expect(resent.update_targets).toEqual([updateTarget])
        expect(resent.scripts).toBe(unconfirmed.scripts)
      }
      // Still unanswered: the copy keeps waiting, and the notice says why.
      expect(container.textContent).toContain('APEX could not confirm the atomic batch save.')
      expect(container.textContent).toContain(resendNotice)
      expect(choice().value).toBe('copy')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  // Validating a reviewed draft again drops the unconfirmed save it is in, so
  // a later save would be a new operation that could store it a second time.
  it('offers no Validate again on a reviewed draft in an unconfirmed save, even once it expires, and Save resends that save', async () => {
    const expiresAt = Date.now() + 10 * 60_000
    stubTLSRepairEndpoints(new Date(expiresAt).toISOString())
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(executableEnterpriseResult(legacyTLSDraft('Login')))
    const clock: { restore?: () => void } = {}
    apiMock.saveEnterpriseArchiveImport
      // The reviewed draft expires while its save goes unanswered.
      .mockImplementationOnce(async () => {
        const now = vi.spyOn(Date, 'now').mockReturnValue(expiresAt + 1)
        clock.restore = () => now.mockRestore()
        throw new ApiError('response interrupted', 500)
      })
      .mockRejectedValueOnce(new ApiError('receipt still finalizing', 500))
      .mockImplementationOnce(async ({ scripts }: { scripts: Array<{ name: string; protocol: string; version: string }> }) => ({
        count: 1,
        scripts: scripts.map(script => ({ id: 'saved-login', name: script.name, protocol: script.protocol, version: script.version, created_at: '2026-10-24T00:00:00Z', script })),
      }))
    const saveFirst = 'Save first: it resends the unconfirmed save, which APEX answers if it was saved.'
    // Only the review's expiry clock is driven by hand.
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'login.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      expect(container.querySelector('button[aria-label="Validate again: login.zip"]')).not.toBeNull()

      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      const unconfirmed = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0]
      expect(container.textContent).toContain('APEX could not confirm the atomic batch save.')

      // Neither the archive's row nor the expired draft's banner offers Validate again.
      expect(container.querySelector('button[aria-label="Validate again: login.zip"]')).toBeNull()
      // The review's expiry clock ticks.
      await act(async () => { vi.advanceTimersByTime(30_000) })
      const banner = container.querySelector<HTMLElement>('.lr-issue-unavailable')!
      expect(banner.querySelector('strong')?.textContent).toBe('This protected draft has expired')
      expect(banner.querySelector('p')?.textContent).toBe(`APEX has not confirmed the earlier save of this draft. ${saveFirst}`)
      expect(banner.querySelector('button')).toBeNull()
      expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Validate again')).toBe(false)

      // Validating the batch leaves it alone and says to save first, not to validate it again.
      await clickButton(findButton(container, 'Validate Script')!)
      expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(container.textContent).toContain(`The reviewed draft with applied repairs is in a save APEX has not confirmed. ${saveFirst}`)
      expect(container.textContent).not.toContain('Only Validate again')

      // Save resends the unconfirmed save itself, expired draft and all.
      // An expired draft's Save otherwise asks for a new import.
      expect(findButton(container, 'Save draft')!.disabled).toBe(false)
      expect(container.textContent).not.toContain('Re-run the import before saving')
      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(3)
      const resent = apiMock.saveEnterpriseArchiveImport.mock.calls[2][0]
      expect(resent.operation_id).toBe(unconfirmed.operation_id)
      expect(resent.scripts).toBe(unconfirmed.scripts)
      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
    } finally {
      clock.restore?.()
      vi.useRealTimers()
      vi.unstubAllGlobals()
    }
  })

  it('saves the re-import choice made since as a new save once the resent unconfirmed save is refused for a stale script to update', async () => {
    stubTLSRepairEndpoints()
    const match = { script_id: 'earlier-login', name: 'Login', updated_at: '2026-10-15T10:00:00Z', content_digest: 'digest-login', matches: 1, same_source: true, edited_since_import: false }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(executableEnterpriseResult(legacyTLSDraft('Login'), { existing_scripts: [match] }))
    apiMock.saveEnterpriseArchiveImport
      .mockRejectedValueOnce(new ApiError('response interrupted', 500))
      .mockRejectedValueOnce(new ApiError('receipt still finalizing', 500))
      .mockRejectedValueOnce(new ApiError('script 1: the script to update changed after review; inspect the source again', 409, {
        error: 'script 1: the script to update changed after review; inspect the source again', code: 'import_update_target_stale', script_index: 0,
      }))
    const updateTarget = { script_id: 'earlier-login', expected_updated_at: '2026-10-15T10:00:00Z', expected_content_digest: 'digest-login' }
    const resendNotice = 'APEX has not confirmed the earlier save of this archive'
    const choice = () => container.querySelector<HTMLSelectElement>('section[aria-label="Imported before"] select')!
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'login.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      const unconfirmed = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0]

      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(choice(), 'copy')
        choice().dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(container.textContent).toContain(resendNotice)
      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()
      // The resend is answered definitively: its update target changed, so
      // nothing was saved under it and nothing is left to reconcile.
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(3)
      const resent = apiMock.saveEnterpriseArchiveImport.mock.calls[2][0]
      expect(resent.operation_id).toBe(unconfirmed.operation_id)
      expect(resent.update_targets).toEqual([updateTarget])
      expect(container.textContent).toContain('The script imported before that this save updates changed after this review, so nothing was saved.')
      expect(container.textContent).not.toContain(resendNotice)
      expect(container.textContent).not.toContain('could not confirm')

      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(4)
      const copy = apiMock.saveEnterpriseArchiveImport.mock.calls[3][0]
      expect(copy.update_targets).toBeUndefined()
      expect(copy.operation_id).not.toBe(unconfirmed.operation_id)
      // The repaired candidate, not a fresh conversion.
      expect(copy.scripts[0].metadata.import.preserved.server_import_attestation_v1).toBe(repairedTLSToken('Login'))
      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('does not convert a repaired draft again after the server refuses it as expired', async () => {
    stubTLSRepairEndpoints()
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(executableEnterpriseResult(legacyTLSDraft('Refused archive')))
    apiMock.saveEnterpriseArchiveImport.mockRejectedValueOnce(new ApiError('Conflict', 409, {
      code: 'import_draft_attestation_invalid',
      error: 'enterprise archive import draft is invalid or expired; run the conversion again',
    }))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'refused.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save draft')!)
      await flushPromises()

      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(container.textContent).toContain('Nothing was saved. Choose Validate again on this archive and re-apply its repairs')
      expect(container.textContent).not.toContain('Choose Convert again')
      // The failed draft cannot be saved again, and nothing converts it.
      const save = findButton(container, 'Save draft')
      expect(save?.disabled).toBe(true)
      await clickButton(save!)
      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)

      await clickButton(findButton(container, 'Validate Script')!)
      expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('refuses an expired repaired draft without a save request while the other archives save', async () => {
    // The repaired candidate expired while another archive was reviewed.
    stubTLSRepairEndpoints('2000-01-01T00:00:00Z')
    const ready = { name: 'Ready archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(file.name === 'expired.zip' ? legacyTLSDraft('Expired archive') : ready))
    apiMock.importEnterpriseArchive.mockImplementation(async () => executableEnterpriseResult(ready))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'expired.zip', { type: 'application/zip' }), new File(['zip'], 'ready.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'ready.zip')

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()

      expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts.map((script: { name: string }) => script.name)).toEqual(['Ready archive'])
      await selectQueueItem(container, 'expired.zip')
      expect(container.textContent).toContain('Nothing was saved. Choose Validate again on this archive and re-apply its repairs')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('counts saves, not conversions, when a repaired draft expired and the other archive waits for review', async () => {
    stubTLSRepairEndpoints('2000-01-01T00:00:00Z')
    const held = { name: 'Held archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(file.name === 'expired.zip' ? legacyTLSDraft('Expired archive') : held))
    // A script changed in APEX since its earlier import holds this conversion for review.
    apiMock.importEnterpriseArchive.mockImplementation(async () => executableEnterpriseResult(held, {
      existing_scripts: [{ script_id: 'earlier', name: 'Held archive', updated_at: '2026-10-15T10:00:00Z', matches: 1, same_source: true, edited_since_import: true }],
    }))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'expired.zip', { type: 'application/zip' }), new File(['zip'], 'held.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'held.zip')

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()

      // The expired reviewed draft is refused without a request, the other
      // archive is converted and held, and nothing reaches the library.
      expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
      expect(apiMock.saveEnterpriseArchiveImport).not.toHaveBeenCalled()
      expect(container.textContent).toContain('Saved 0 of 2 enterprise script archives; 1 needs review before saving; 1 failed.')
      expect(container.textContent).not.toMatch(/Converted \d+ of 2/)
      await selectQueueItem(container, 'expired.zip')
      expect(container.textContent).toContain('Nothing was saved. Choose Validate again on this archive and re-apply its repairs')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('counts saves, not conversions, when the server refuses every repaired draft in the batch', async () => {
    stubTLSRepairEndpoints()
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(legacyTLSDraft(file.name === 'first.zip' ? 'First archive' : 'Second archive')))
    apiMock.saveEnterpriseArchiveImport.mockRejectedValueOnce(new ApiError('Conflict', 409, {
      code: 'import_draft_attestation_invalid',
      error: 'enterprise archive import draft is invalid or expired; run the conversion again',
    }))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'first.zip', { type: 'application/zip' }), new File(['zip'], 'second.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'second.zip')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()

      // Neither archive is converted again, and nothing reaches the library.
      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(container.textContent).toContain('Saved 0 of 2 enterprise script archives; 2 failed.')
      expect(container.textContent).not.toMatch(/Converted \d+ of 2/)
      expect(container.textContent).not.toContain('Choose Convert again')
      expect(container.textContent).toContain('Nothing was saved. Choose Validate again on this archive and re-apply its repairs')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('keeps a reviewed draft that is still valid when the server refuses another one in the batch', async () => {
    // Both archives are repaired; the first repaired candidate expires while
    // the batch is saved, so the server refuses the batch.
    const firstExpiresAt = Date.now() + 10 * 60_000
    stubTLSRepairEndpoints(name => name === 'First archive' ? new Date(firstExpiresAt).toISOString() : '2099-09-19T00:00:00Z')
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(legacyTLSDraft(file.name === 'first.zip' ? 'First archive' : 'Second archive')))
    const clock: { restore?: () => void } = {}
    apiMock.saveEnterpriseArchiveImport.mockImplementationOnce(async () => {
      const now = vi.spyOn(Date, 'now').mockReturnValue(firstExpiresAt + 1)
      clock.restore = () => now.mockRestore()
      throw new ApiError('Conflict', 409, {
        code: 'import_draft_attestation_invalid',
        error: 'enterprise archive import draft is invalid or expired; run the conversion again',
      })
    })
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'first.zip', { type: 'application/zip' }), new File(['zip'], 'second.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'second.zip')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()

      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts.map(attestationOf)).toEqual([repairedTLSToken('First archive'), repairedTLSToken('Second archive')])
      expect(container.textContent).toContain('Saved 0 of 2 enterprise script archives; 1 failed.')
      const texts = (selector: string) => Array.from(container.querySelectorAll(selector)).map(element => element.textContent || '')
      const refused = 'Nothing was saved. Choose Validate again on this archive and re-apply its repairs'
      // The expired draft is the one refused.
      await selectQueueItem(container, 'first.zip')
      expect(texts('.lr-error').some(text => text.includes(refused))).toBe(true)
      // The other keeps its review and its repairs, and says why nothing was saved.
      await selectQueueItem(container, 'second.zip')
      expect(texts('.lr-error').some(text => text.includes(refused))).toBe(false)
      expect(texts('.settings-notice')).toContain('Another draft in this batch could not be saved, so nothing was saved. Save again to keep this reviewed draft.')

      // Saving again reuses the kept draft, repairs and all, without the refused one.
      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()
      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      const [saved] = apiMock.saveEnterpriseArchiveImport.mock.calls[1][0].scripts
      expect(apiMock.saveEnterpriseArchiveImport.mock.calls[1][0].scripts).toHaveLength(1)
      expect(attestationOf(saved)).toBe(repairedTLSToken('Second archive'))
      expect(saved.config.http.tls).toEqual({ min_version: '1.2', max_version: '1.3' })
    } finally {
      clock.restore?.()
      vi.unstubAllGlobals()
    }
  })

  it('tells a mixed batch the server refused which reviewed drafts were kept and which need their repairs again', async () => {
    // Two repaired archives and one converted fresh: the first repaired
    // candidate expires while the batch is saved, so the server refuses it.
    const firstExpiresAt = Date.now() + 10 * 60_000
    stubTLSRepairEndpoints(name => name === 'First archive' ? new Date(firstExpiresAt).toISOString() : '2099-09-19T00:00:00Z')
    const fresh = { name: 'Fresh archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(file.name === 'fresh.zip' ? fresh : legacyTLSDraft(file.name === 'first.zip' ? 'First archive' : 'Second archive')))
    apiMock.importEnterpriseArchive.mockImplementation(async () => executableEnterpriseResult(fresh))
    const clock: { restore?: () => void } = {}
    apiMock.saveEnterpriseArchiveImport.mockImplementationOnce(async () => {
      const now = vi.spyOn(Date, 'now').mockReturnValue(firstExpiresAt + 1)
      clock.restore = () => now.mockRestore()
      throw new ApiError('Conflict', 409, {
        code: 'import_draft_attestation_invalid',
        error: 'enterprise archive import draft is invalid or expired; run the conversion again',
      })
    })
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, ['first.zip', 'second.zip', 'fresh.zip'].map(name => new File(['zip'], name, { type: 'application/zip' })))
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'second.zip')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'fresh.zip')

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()

      expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts.map((script: { name: string }) => script.name).sort()).toEqual(['First archive', 'Fresh archive', 'Second archive'])
      // Only the refused draft needs its repairs again; the kept one is saved with the fresh drafts.
      expect(container.textContent).toContain('An invalid or expired import draft refused the batch, so nothing was saved. Choose Convert again to generate fresh drafts for archives without applied repairs and save the reviewed draft kept with its repairs; choose Validate again on the refused repaired archive and re-apply its repairs. No individual script save will be attempted.')
      expect(container.textContent).not.toContain('re-apply their repairs')
      await selectQueueItem(container, 'second.zip')
      expect(container.textContent).toContain('Another draft in this batch could not be saved, so nothing was saved. Save again to keep this reviewed draft.')
    } finally {
      clock.restore?.()
      vi.unstubAllGlobals()
    }
  })

  it('tells a mixed batch the server refused that its one reviewed draft needs its repairs again', async () => {
    stubTLSRepairEndpoints()
    const fresh = { name: 'Fresh archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(file.name === 'fresh.zip' ? fresh : legacyTLSDraft('Repaired archive')))
    apiMock.importEnterpriseArchive.mockImplementation(async () => executableEnterpriseResult(fresh))
    apiMock.saveEnterpriseArchiveImport.mockRejectedValueOnce(new ApiError('Conflict', 409, {
      code: 'import_draft_attestation_invalid',
      error: 'enterprise archive import draft is invalid or expired; run the conversion again',
    }))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, ['repaired.zip', 'fresh.zip'].map(name => new File(['zip'], name, { type: 'application/zip' })))
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'fresh.zip')

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()

      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(container.textContent).toContain('The import drafts are invalid or expired and could not be saved. Choose Convert again to generate fresh drafts for archives without applied repairs; choose Validate again on the repaired archive and re-apply its repairs. No individual script save will be attempted.')
      expect(container.textContent).not.toContain('kept with')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('validates the refused archive again without starting over the reviewed draft the refusal kept', async () => {
    // A mixed batch: the first repaired candidate expires while the batch is
    // saved, so the server refuses it and the second reviewed draft is kept.
    const firstExpiresAt = Date.now() + 10 * 60_000
    stubTLSRepairEndpoints(name => name === 'First archive' ? new Date(firstExpiresAt).toISOString() : '2099-09-19T00:00:00Z')
    const fresh = { name: 'Fresh archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    const draftFor = (file: File) => file.name === 'fresh.zip' ? fresh : legacyTLSDraft(file.name === 'first.zip' ? 'First archive' : 'Second archive')
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(draftFor(file)))
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => executableEnterpriseResult(draftFor(file)))
    const clock: { restore?: () => void } = {}
    apiMock.saveEnterpriseArchiveImport.mockImplementationOnce(async () => {
      const now = vi.spyOn(Date, 'now').mockReturnValue(firstExpiresAt + 1)
      clock.restore = () => now.mockRestore()
      throw new ApiError('Conflict', 409, {
        code: 'import_draft_attestation_invalid',
        error: 'enterprise archive import draft is invalid or expired; run the conversion again',
      })
    })
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, ['first.zip', 'second.zip', 'fresh.zip'].map(name => new File(['zip'], name, { type: 'application/zip' })))
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'second.zip')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()
      expect(container.textContent).toContain('choose Validate again on the refused repaired archive and re-apply its repairs')
      // The refused archive has its own control to start over.
      expect(container.querySelector('button[aria-label="Validate again: first.zip"]')).toBeTruthy()

      // Validating the batch again, with the kept draft selected, starts over
      // the refused archive and the one without repairs, not the kept draft.
      const validations = apiMock.validateEnterpriseArchiveImport.mock.calls.length
      await clickButton(findButton(container, 'Validate 3 Scripts')!)
      await flushPromises()
      expect(apiMock.validateEnterpriseArchiveImport.mock.calls.slice(validations).map(([file]) => file.name)).toEqual(['first.zip', 'fresh.zip'])
      await selectQueueItem(container, 'second.zip')
      expect(Array.from(container.querySelectorAll('.settings-notice')).map(element => element.textContent || '')).toContain('Another draft in this batch could not be saved, so nothing was saved. Save again to keep this reviewed draft.')

      // The next save keeps its repairs and converts only the other two.
      const conversions = apiMock.importEnterpriseArchive.mock.calls.length
      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()
      expect(apiMock.importEnterpriseArchive.mock.calls.slice(conversions).map(([file]) => file.name)).toEqual(['first.zip', 'fresh.zip'])
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      const kept = apiMock.saveEnterpriseArchiveImport.mock.calls[1][0].scripts.find((script: { name: string }) => script.name === 'Second archive')
      expect(attestationOf(kept)).toBe(repairedTLSToken('Second archive'))
      expect(kept.config.http.tls).toEqual({ min_version: '1.2', max_version: '1.3' })
    } finally {
      clock.restore?.()
      vi.unstubAllGlobals()
    }
  })

  it('keeps a reviewed draft when its archive is validated again, and starts it over from its own Validate again', async () => {
    const repairs = stubTLSRepairEndpoints()
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(executableEnterpriseResult(legacyTLSDraft('Kept archive')))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'kept.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      expect(repairs.applies()).toHaveLength(1)

      // Validating again does not silently discard the applied repair.
      await clickButton(findButton(container, 'Validate Script')!)
      expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(container.textContent).toContain('The reviewed draft with applied repairs is kept; save it, or choose Validate again on its archive to start over.')

      // The archive's own control starts it over, repairs and all.
      await clickButton(container.querySelector<HTMLButtonElement>('button[aria-label="Validate again: kept.zip"]')!)
      expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      expect(container.textContent).toContain('Validation finished.')
      expect(container.querySelector('button[aria-label="Validate again: kept.zip"]')).toBeNull()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('renews an expired reviewed draft only from Validate again, and never asks to save it', async () => {
    // The repaired candidate expired while it was reviewed.
    stubTLSRepairEndpoints('2000-01-01T00:00:00Z')
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(executableEnterpriseResult(legacyTLSDraft('Expired archive')))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'expired.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      const banner = () => container.querySelector<HTMLElement>('.lr-issue-unavailable')
      expect(banner()?.querySelector('strong')?.textContent).toBe('This protected draft has expired')
      expect(banner()?.querySelector('p')?.textContent).toBe('It can no longer be saved. Only Validate again on this archive renews it, and the repairs applied to it are discarded.')
      // Archive setup's Validate leaves a kept draft alone, so the banner does not lead there.
      expect(Array.from(banner()!.querySelectorAll('button')).map(button => button.textContent)).toEqual(['Validate again'])

      // Validating from archive setup says the draft cannot be saved, and how it is renewed.
      await clickButton(findButton(container, 'Validate Script')!)
      expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(container.textContent).toContain('The reviewed draft with applied repairs has expired and can no longer be saved. Only Validate again on its archive renews it, and the repairs applied to it are discarded.')
      expect(container.textContent).not.toContain('save it')

      // The banner's Validate again renews it, as the archive's own control does.
      await clickButton(banner()!.querySelector('button')!)
      expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      expect(container.textContent).toContain('Validation finished.')
      expect(container.querySelector('button[aria-label="Validate again: expired.zip"]')).toBeNull()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('says which reviewed drafts are kept and which expired when the batch is validated again', async () => {
    stubTLSRepairEndpoints(name => name === 'Expired archive' ? '2000-01-01T00:00:00Z' : '2099-09-19T00:00:00Z')
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(legacyTLSDraft(file.name === 'expired.zip' ? 'Expired archive' : 'Kept archive')))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'kept.zip', { type: 'application/zip' }), new File(['zip'], 'expired.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate 2 Scripts')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'expired.zip')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Validate 2 Scripts')!)
      expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      expect(container.textContent).toContain('1 reviewed draft with applied repairs is kept; save it, or choose Validate again on its archive to start over. 1 reviewed draft with applied repairs has expired and can no longer be saved. Only Validate again on its archive renews it, and the repairs applied to it are discarded.')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('says a held reviewed draft was kept, not converted again', async () => {
    stubTLSRepairEndpoints()
    // A script changed in APEX since its earlier import holds the second archive for an update-or-copy choice.
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => file.name === 'ready.zip'
      ? executableEnterpriseResult(legacyTLSDraft('Ready archive'))
      : executableEnterpriseResult(legacyTLSDraft('Held archive'), {
        existing_scripts: [{ script_id: 'earlier', name: 'Held archive', updated_at: '2026-10-15T10:00:00Z', matches: 1, same_source: true, edited_since_import: true }],
      }))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'ready.zip', { type: 'application/zip' }), new File(['zip'], 'held.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'held.zip')
      await applyGuidedTLSRepair(container)

      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()

      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      expect(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts.map(attestationOf)).toEqual([repairedTLSToken('Ready archive')])
      await selectQueueItem(container, 'held.zip')
      const notices = Array.from(container.querySelectorAll('.settings-notice')).map(element => element.textContent || '')
      expect(notices).toContain('Reviewed draft kept. A script imported before was changed in APEX since; under Imported before, choose Update existing or Create a copy, then save.')
      expect(notices.some(notice => notice.includes('Conversion complete'))).toBe(false)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('keeps a held reviewed draft when the batch is validated again with it selected, and starts it over from its own Validate again', async () => {
    stubTLSRepairEndpoints()
    // A script changed in APEX since its earlier import holds the archive for an update-or-copy choice.
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => file.name === 'ready.zip'
      ? executableEnterpriseResult(legacyTLSDraft('Ready archive'))
      : executableEnterpriseResult(legacyTLSDraft('Held archive'), {
        existing_scripts: [{ script_id: 'earlier', name: 'Held archive', updated_at: '2026-10-15T10:00:00Z', matches: 1, same_source: true, edited_since_import: true }],
      }))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'ready.zip', { type: 'application/zip' }), new File(['zip'], 'held.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      await selectQueueItem(container, 'held.zip')
      await applyGuidedTLSRepair(container)
      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()
      await selectQueueItem(container, 'held.zip')
      expect(Array.from(container.querySelectorAll('.settings-notice')).map(element => element.textContent || '')).toContain('Reviewed draft kept. A script imported before was changed in APEX since; under Imported before, choose Update existing or Create a copy, then save.')

      // Validating again does not silently start the held reviewed draft over.
      const validations = apiMock.validateEnterpriseArchiveImport.mock.calls.length
      await clickButton(findButton(container, 'Validate 2 Scripts')!)
      await flushPromises()
      expect(apiMock.validateEnterpriseArchiveImport.mock.calls.slice(validations)).toEqual([])
      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      expect(container.textContent).toContain('The reviewed draft with applied repairs is kept; save it, or choose Validate again on its archive to start over.')

      // The archive's own control starts it over, repairs and all.
      const again = container.querySelector<HTMLButtonElement>('button[aria-label="Validate again: held.zip"]')
      expect(again).toBeTruthy()
      // The saved archive has nothing left to validate, so it has no such control.
      expect(container.querySelector('button[aria-label="Validate again: ready.zip"]')).toBeNull()
      await clickButton(again!)
      await flushPromises()
      expect(apiMock.validateEnterpriseArchiveImport.mock.calls.slice(validations).map(([file]) => file.name)).toEqual(['held.zip'])
      expect(container.querySelector('button[aria-label="Validate again: held.zip"]')).toBeNull()
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('lays out the Validate again control from the stylesheet, as the row Remove control', async () => {
    stubTLSRepairEndpoints()
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(executableEnterpriseResult(legacyTLSDraft('Kept archive')))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'kept.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)
      const again = container.querySelector<HTMLButtonElement>('button[aria-label="Validate again: kept.zip"]')!
      expect(again.classList.contains('lr-file-revalidate')).toBe(true)
      expect(again.getAttribute('style')).toBeNull()
      // @ts-expect-error Vitest runs in Node, but the dashboard app tsconfig intentionally omits Node types.
      const { readFileSync } = await import('node:fs')
      const cwd = (globalThis as typeof globalThis & { process: { cwd: () => string } }).process.cwd()
      const importCss = readFileSync(`${cwd}/src/components/EnterpriseArchiveImport.css`, 'utf8') as string
      expect(cssRule(importCss, '.lr-file-revalidate')).toContain('flex: 0 0 auto;')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('preserves an edited validated review when another archive is added and validated', async () => {
    stubTLSRepairEndpoints()
    const added = { name: 'Added archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    const addedFile = new File(['zip'], 'added.zip', { type: 'application/zip' })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(file.name === 'repaired.zip' ? legacyTLSDraft('Kept archive') : added))
    apiMock.importEnterpriseArchive.mockImplementation(async () => executableEnterpriseResult(added))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'repaired.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await applyGuidedTLSRepair(container)

      await addArchiveFiles(container, [addedFile])
      await clickButton(findButton(container, 'Validate 2 Scripts')!)
      await flushPromises()

      expect(apiMock.validateEnterpriseArchiveImport.mock.calls.map(([file]) => file.name)).toEqual(['repaired.zip', 'added.zip'])
      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()
      expect(apiMock.importEnterpriseArchive.mock.calls.map(([file]) => file)).toEqual([addedFile])
      const scripts = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts
      expect(scripts.map(attestationOf)).toEqual([repairedTLSToken('Kept archive'), undefined])
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('validates and saves an archive added next to a reviewed draft under its own detected name', async () => {
    stubTLSRepairEndpoints()
    // The server names a draft from the name option, or detects one.
    const added = (name?: string) => ({ name: name || 'Added archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File, options: { name?: string }) => executableEnterpriseResult(file.name === 'first.zip' ? legacyTLSDraft(options.name || 'First archive') : added(options.name)))
    apiMock.importEnterpriseArchive.mockImplementation(async (_file: File, options: { name?: string }) => executableEnterpriseResult(added(options.name)))
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'first.zip', { type: 'application/zip' })])
      const name = container.querySelector<HTMLInputElement>('input[placeholder="Auto-detected from .usr file"]')!
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(name, 'Checkout flow')
        name.dispatchEvent(new Event('input', { bubbles: true }))
      })
      await clickImportAction(container, 'Validate Only')
      expect(apiMock.validateEnterpriseArchiveImport.mock.calls[0][1]).toEqual(expect.objectContaining({ name: 'Checkout flow' }))
      await applyGuidedTLSRepair(container)

      await addArchiveFiles(container, [new File(['zip'], 'added.zip', { type: 'application/zip' })])
      await clickButton(findButton(container, 'Validate 2 Scripts')!)
      await flushPromises()

      // Only the added archive is validated, and the first one's name is not applied to it.
      expect(apiMock.validateEnterpriseArchiveImport.mock.calls.map(([file]) => file.name)).toEqual(['first.zip', 'added.zip'])
      expect(apiMock.validateEnterpriseArchiveImport.mock.calls[1][1].name).toBeUndefined()
      await selectQueueItem(container, 'added.zip')
      await clickButton(findButton(container, 'DSL Preview')!)
      const reviewedDraft = container.querySelector('.script-import-review-preview pre')?.textContent || ''
      expect(reviewedDraft).toContain('"name": "Added archive"')
      expect(reviewedDraft).not.toContain('Checkout flow')

      // The save converts it under the same name its review showed.
      await clickButton(findButton(container, 'Save reviewed drafts')!)
      await flushPromises()
      expect(apiMock.importEnterpriseArchive.mock.calls.map(([file, options]) => [file.name, options.name])).toEqual([['added.zip', undefined]])
      expect(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts.map((script: { name: string }) => script.name)).toEqual(['Checkout flow', 'Added archive'])
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('saves the one validated archive of a batch without the script name typed before the batch', async () => {
    const draft = (name?: string) => ({ name: name || 'First archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File, options: { name?: string }) => {
      if (file.name === 'broken.zip') throw new Error('The archive could not be read.')
      return executableEnterpriseResult(draft(options.name))
    })
    apiMock.importEnterpriseArchive.mockImplementation(async (_file: File, options: { name?: string }) => executableEnterpriseResult(draft(options.name)))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
    await flushPromises()
    await addArchiveFiles(container, [new File(['zip'], 'first.zip', { type: 'application/zip' })])
    const name = container.querySelector<HTMLInputElement>('input[placeholder="Auto-detected from .usr file"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(name, 'Checkout flow')
      name.dispatchEvent(new Event('input', { bubbles: true }))
    })
    // The name field is disabled once a second archive is queued, and keeps its value.
    await addArchiveFiles(container, [new File(['zip'], 'broken.zip', { type: 'application/zip' })])
    await clickButton(findButton(container, 'Validate 2 Scripts')!)
    await flushPromises()
    expect(apiMock.validateEnterpriseArchiveImport.mock.calls.map(([file, options]) => [file.name, options.name])).toEqual([['first.zip', undefined], ['broken.zip', undefined]])

    // Only first.zip is saved; it is converted under the name its review showed.
    await clickButton(findButton(container, 'Save reviewed drafts')!)
    await flushPromises()
    expect(apiMock.importEnterpriseArchive.mock.calls.map(([file, options]) => [file.name, options.name])).toEqual([['first.zip', undefined]])
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts.map((script: { name: string }) => script.name)).toEqual(['First archive'])
  })

  it('saves an archive validated alone under its script name after another archive is queued unvalidated', async () => {
    const draft = (name?: string) => ({ name: name || 'Detected archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (_file: File, options: { name?: string }) => executableEnterpriseResult(draft(options.name)))
    apiMock.importEnterpriseArchive.mockImplementation(async (_file: File, options: { name?: string }) => executableEnterpriseResult(draft(options.name)))
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
    await flushPromises()
    await addArchiveFiles(container, [new File(['zip'], 'a.zip', { type: 'application/zip' })])
    const name = container.querySelector<HTMLInputElement>('input[placeholder="Auto-detected from .usr file"]')!
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(name, 'Checkout flow')
      name.dispatchEvent(new Event('input', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await flushPromises()
    expect(apiMock.validateEnterpriseArchiveImport.mock.calls.map(([file, options]) => [file.name, options.name])).toEqual([['a.zip', 'Checkout flow']])

    // A second archive queued without validating does not change the name a.zip's review showed.
    await addArchiveFiles(container, [new File(['zip'], 'b.zip', { type: 'application/zip' })])
    await selectQueueItem(container, 'a.zip')
    await clickButton(findButton(container, 'Save reviewed drafts')!)
    await flushPromises()
    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
    expect(apiMock.importEnterpriseArchive.mock.calls.map(([file, options]) => [file.name, options.name])).toEqual([['a.zip', 'Checkout flow']])
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts.map((script: { name: string }) => script.name)).toEqual(['Checkout flow'])
  })

  it("keeps the other lane's repair when the editor saves one lane of a validated archive", async () => {
    stubTLSRepairEndpoints()
    const onEdit = vi.fn()
    const onImported = vi.fn()
    const firstLane = { name: 'First Lane', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'First request', type: 'request', method: 'GET', target: '/' }] }
    const secondLane = legacyTLSDraft('Second Lane')
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({ ...executableEnterpriseResult(firstLane), scripts: [firstLane, secondLane] })
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} onImported={onImported} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['lanes'], 'lanes.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await clickButton(findButton(container, 'Open draft in Visual Editor')!)
      await flushPromises()
      const recordSave = onEdit.mock.calls[0]?.[2] as ((saved: { id: string; name: string }) => void) | undefined
      expect(recordSave).toBeTruthy()

      const secondTab = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.getAttribute('aria-label') === 'Review generated script Second Lane')!
      await clickButton(secondTab)
      await applyGuidedTLSRepair(container)

      const saved = { id: 'script-first-lane', name: 'First Lane', protocol: 'http', version: '1.0.0', created_at: '2026-10-09T00:00:00Z' }
      await act(async () => { recordSave!(saved) })
      await flushPromises()

      // The archive is promoted in place instead of being converted again.
      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      expect(container.textContent).not.toContain('Converting the remaining drafts of lanes.zip again')
      expect(onImported).toHaveBeenCalledWith({ scripts: [saved], stayInImportReview: true })
      expect(container.textContent).toContain('Saved First Lane to the script library')

      await clickButton(findButton(container, 'Save to script library')!)
      await flushPromises()

      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      const [lane] = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts
      expect(lane.name).toBe('Second Lane')
      expect(attestationOf(lane)).toBe(repairedTLSToken('Second Lane'))
      expect(lane.config.http.tls).toEqual({ min_version: '1.2', max_version: '1.3' })
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it("keeps a repaired lane's refreshed credential requirements on that lane of a validated archive", async () => {
    const repairs = stubTLSRepairEndpoints()
    const firstToken = { id: 'first-token', path: '/actions/0/headers/Authorization', label: 'First token', suggested_name: 'FIRST_TOKEN', script_index: 0, script_name: 'First Lane' }
    const secondToken = { id: 'second-token', path: '/actions/0/headers/Authorization', label: 'Second token', suggested_name: 'SECOND_TOKEN', script_index: 1, script_name: 'Second Lane' }
    // The repair re-discovers the second lane in isolation, so the server
    // numbers its refreshed requirement from script_index 0.
    const repairFetch = globalThis.fetch
    vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
      const response = await repairFetch(input, init)
      if (!String(input).endsWith('/scripts/import/repairs/apply')) return response
      return new Response(JSON.stringify({ ...await response.json(), secret_binding_requirements: [{ ...secondToken, script_index: 0 }] }), { status: 200, headers: { 'content-type': 'application/json' } })
    })
    const firstLane = { name: 'First Lane', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'First request', type: 'request', method: 'GET', target: '/', headers: { Authorization: '[REDACTED]' } }] }
    const resolvedFirstLane = { ...firstLane, actions: [{ ...firstLane.actions[0], headers: { Authorization: '{{secret.FIRST_TOKEN}}' } }] }
    const repairedSecondLane = legacyTLSDraft('Second Lane', repairedTLSToken('Second Lane'), { min_version: '1.2', max_version: '1.3' })
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({ ...executableEnterpriseResult(firstLane, { secret_binding_requirements: [firstToken, secondToken] }), scripts: [firstLane, legacyTLSDraft('Second Lane')] })
    apiMock.applySecretBindings
      .mockResolvedValueOnce({ script: repairedSecondLane, secret_binding_requirements: [] })
      .mockResolvedValueOnce({ script: resolvedFirstLane, secret_binding_requirements: [] })
    const credentialNames = () => Array.from(container.querySelectorAll<HTMLInputElement>('.secret-binding-review input[type="text"]')).map(input => input.value)
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onImported={vi.fn()} />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['lanes'], 'lanes.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      const secondTab = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.getAttribute('aria-label') === 'Review generated script Second Lane')!
      await clickButton(secondTab)
      await applyGuidedTLSRepair(container)
      expect(repairs.applies()).toHaveLength(1)
      // The refreshed requirement stays on the lane that was repaired.
      expect(credentialNames()).toEqual(['SECOND_TOKEN'])

      // Saving prepares the repaired lane's credential for that lane, then
      // the first lane's own credential, unchanged.
      await clickButton(findButton(container, 'Save to script library')!)
      expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1)
      expect(apiMock.applySecretBindings).toHaveBeenNthCalledWith(1, {
        script: repairedSecondLane,
        script_index: 1,
        bindings: [{ requirement_id: 'second-token', secret_name: 'SECOND_TOKEN' }],
      })
      expect(credentialNames()).toEqual(['FIRST_TOKEN'])
      await clickButton(findButton(container, 'Save remaining 2 scripts atomically')!)
      await flushPromises()

      expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(2)
      expect(apiMock.applySecretBindings).toHaveBeenNthCalledWith(2, {
        script: firstLane,
        script_index: 0,
        bindings: [{ requirement_id: 'first-token', secret_name: 'FIRST_TOKEN' }],
      })
      expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
      expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
      const [first, second] = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts
      expect(first).toEqual(expect.objectContaining({ name: 'First Lane', actions: resolvedFirstLane.actions }))
      expect(second.name).toBe('Second Lane')
      expect(attestationOf(second)).toBe(repairedTLSToken('Second Lane'))
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('surfaces credential preparation failures while the credential panel is hidden and permits retry', async () => {
    const script = {
      name: 'Reviewed credential failure', version: '1.0.0', protocol: 'http', config: {},
      actions: [{ name: 'Request', type: 'GET', target: 'https://example.test', headers: { Authorization: '[REDACTED]' } }],
    }
    const resolved = { ...script, actions: [{ ...script.actions[0], headers: { Authorization: '{{secret.REVIEW_TOKEN}}' } }] }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script, {
      secret_binding_requirements: [{ id: 'token', path: '/actions/0/headers/Authorization', label: 'Token', suggested_name: 'REVIEW_TOKEN', script_index: 0 }],
    }))
    apiMock.applySecretBindings.mockRejectedValueOnce(new Error('The protected draft changed; retry credential preparation.'))
      .mockResolvedValueOnce({ script: resolved, secret_binding_requirements: [] })
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const input = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [new File(['test'], 'reviewed-failure.zip', { type: 'application/zip' })] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    expect(container.querySelector('.secret-binding-review')?.closest('[hidden]')).not.toBeNull()

    await clickButton(findButton(container, 'Save to script library')!)

    const visibleError = container.querySelector<HTMLElement>('.lr-error[role="alert"]')
    expect(visibleError?.textContent).toBe('The protected draft changed; retry credential preparation.')
    expect(visibleError?.closest('[hidden]')).toBeNull()
    expect(findButton(container, 'Preparing credentials')).toBeUndefined()
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(apiMock.importEnterpriseArchive).not.toHaveBeenCalled()
    expect(apiMock.createProjectSecrets).not.toHaveBeenCalled()
    expect(apiMock.migrateImportSecrets).not.toHaveBeenCalled()
    expect(findButton(container, 'Save to script library')?.disabled).toBe(false)

    await clickButton(findButton(container, 'Save to script library')!)
    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(2)
    expect(container.querySelector('.lr-error[role="alert"]')).toBeNull()
  })

  it('stages a conversion with redacted credentials until its secret binding is applied', async () => {
    const redactedScript = {
      name: 'Redacted Enterprise Login',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'Login',
        type: 'request',
        method: 'POST',
        target: '/login',
        body: 'password=[REDACTED]',
      }],
    }
    const resolvedScript = {
      ...redactedScript,
      actions: [{
        ...redactedScript.actions[0],
        body: 'password={{secret.LOGIN_PASSWORD}}',
      }],
    }
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      scripts: [redactedScript],
      script: redactedScript,
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        project_file: 'Login.usr',
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'No migration blockers.',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
      secret_binding_requirements: [{
        id: 'login-password',
        path: '/actions/0/body',
        label: 'Login — Password',
        context: 'Form credential',
        suggested_name: 'LOGIN_PASSWORD',
        script_index: 0,
        script_name: 'Redacted Enterprise Login',
      }],
    })
    apiMock.applySecretBindings.mockResolvedValueOnce({
      script: resolvedScript,
      secret_binding_requirements: [],
    })
    let resolveSave: ((value: unknown) => void) | undefined
    apiMock.createScript.mockReturnValueOnce(new Promise(resolve => { resolveSave = resolve }))

    await act(async () => {
      root.render(<EnterpriseArchiveImport projectId="project-1" />)
    })
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')
    expect(fileInput).not.toBeNull()
    const file = new File(['zip-content'], 'login.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput!, 'files', { configurable: true, value: [file] })
      fileInput!.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')
    const convertButton = findButton(container, 'Save to script library')
    expect(convertButton).toBeDefined()
    await clickButton(convertButton!)

    expect(container.textContent).toContain('Resolve the redacted credential bindings before saving')
    expect(container.textContent).toContain('Credential groups (1)')
    expect(apiMock.createScript).not.toHaveBeenCalled()
    const save = findButton(container, 'Save to script library with 1 secret to configure')
    expect(save?.disabled).toBe(false)
    act(() => {
      save?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      save?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1)
    expect(apiMock.applySecretBindings).toHaveBeenCalledWith({
      script: redactedScript,
      script_index: 0,
      bindings: [{ requirement_id: 'login-password', secret_name: 'LOGIN_PASSWORD' }],
    })
    await clickButton(findButton(container, 'DSL Preview')!)
    expect(container.textContent).toContain('{{secret.LOGIN_PASSWORD}}')
    expect(container.textContent).toContain('Secret bindings applied to Redacted Enterprise Login. Other generated scripts remain independent.')
    expect(container.textContent).not.toContain('Resolve every redacted credential binding before saving this script.')
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      actions: [expect.objectContaining({ body: 'password={{secret.LOGIN_PASSWORD}}' })],
    }), 'project-1', undefined)
    expect(findButton(container, 'Saving…')?.disabled).toBe(true)
    const assertionOption = Array.from(container.querySelectorAll<HTMLLabelElement>('.lr-checkbox'))
      .find(label => label.textContent?.includes('Add default status_code assertions'))
      ?.querySelector<HTMLInputElement>('input')
    expect(assertionOption?.disabled).toBe(true)
    const reviewedAssertionOption = assertionOption?.checked
    await act(async () => {
      assertionOption?.click()
    })
    expect(assertionOption?.checked).toBe(reviewedAssertionOption)
    await act(async () => {
      resolveSave?.({
        id: 'saved-redacted', name: resolvedScript.name, protocol: resolvedScript.protocol,
        version: resolvedScript.version, created_at: '2026-05-17T00:00:00Z', script: resolvedScript,
      })
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(apiMock.deleteScript).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Saved Redacted Enterprise Login to the script library')
  })

  it('reuses a configured project secret when an atomic enterprise script save is retried', async () => {
    const redactedScript = {
      name: 'Enterprise Credential Retry',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'Login',
        type: 'request',
        method: 'POST',
        target: '/login',
        body: 'password=[REDACTED]',
      }],
    }
    const resolvedScript = {
      ...redactedScript,
      actions: [{
        ...redactedScript.actions[0],
        body: 'password={{secret.ENTERPRISE_LOGIN_PASSWORD}}',
      }],
    }
    apiMock.importEnterpriseArchive.mockResolvedValueOnce(executableEnterpriseResult(redactedScript, {
      secret_binding_requirements: [{
        id: 'enterprise-login-password',
        path: '/actions/0/body',
        label: 'Login — Password',
        context: 'Form credential used by the imported enterprise script.',
        suggested_name: 'ENTERPRISE_LOGIN_PASSWORD',
        script_index: 0,
        script_name: redactedScript.name,
      }],
    }))
    apiMock.applySecretBindings.mockResolvedValueOnce({
      script: resolvedScript,
      secret_binding_requirements: [],
    })
    apiMock.saveEnterpriseArchiveImport
      .mockRejectedValueOnce(new Error('atomic enterprise script save unavailable'))
      .mockResolvedValueOnce({
        count: 1,
        scripts: [{
          id: 'saved-enterprise-retry',
          name: resolvedScript.name,
          protocol: resolvedScript.protocol,
          version: resolvedScript.version,
          created_at: '2026-05-17T00:00:00Z',
          script: resolvedScript,
        }],
      })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['zip-content'], 'credential-retry.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)

    const valueInput = container.querySelector<HTMLInputElement>('input[aria-label="Secret value for ENTERPRISE_LOGIN_PASSWORD"]')!
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set
      setter?.call(valueInput, 'write-only-enterprise-password')
      valueInput.dispatchEvent(new Event('input', { bubbles: true }))
    })
    const firstSave = container.querySelector<HTMLButtonElement>('.script-import-review-actions button:last-child')!
    await clickButton(firstSave)

    expect(apiMock.createProjectSecrets).toHaveBeenCalledTimes(1)
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('atomic enterprise script save unavailable')
    expect(container.textContent).toContain('remain in Project Secrets independently of script saving')
    expect(container.textContent).toContain('retrying this save reuses those configured values')
    expect(container.textContent).not.toContain('write-only-enterprise-password')
    const firstOperationID = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].operation_id

    const retry = container.querySelector<HTMLButtonElement>('.script-import-review-actions button:last-child')!
    await clickButton(retry)

    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[1][0].operation_id).toBe(firstOperationID)
    expect(apiMock.createProjectSecrets).toHaveBeenCalledTimes(1)
  })

  it('reports the complete atomic batch when Back is clicked during its save', async () => {
    const onClose = vi.fn()
    const onImported = vi.fn()
    const first = {
      name: 'First Converted Script',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{ name: 'First', type: 'request', method: 'GET', target: '/first' }],
    }
    const second = {
      name: 'Second Converted Script',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{ name: 'Second', type: 'request', method: 'GET', target: '/second' }],
    }
    const result = {
      ...executableEnterpriseResult(first),
      script: first,
      scripts: [first, second],
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(result)
    apiMock.importEnterpriseArchive.mockResolvedValueOnce(result)
    let resolveBatchSave!: (value: unknown) => void
    apiMock.saveEnterpriseArchiveImport.mockReturnValueOnce(new Promise(resolve => {
      resolveBatchSave = resolve
    }))

    await act(async () => root.render(
      <EnterpriseArchiveImport
        projectId="project-1"
        onClose={onClose}
        onImported={onImported}
      />,
    ))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['batch'], 'batch.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await act(async () => {
      findButton(container, 'Save to script library')?.click()
      await Promise.resolve()
      await Promise.resolve()
    })
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [
        expect.objectContaining({ name: first.name }),
        expect.objectContaining({ name: second.name }),
      ],
    }))

    await clickButton(findButton(container, 'Back')!)
    expect(onClose).toHaveBeenCalledTimes(1)

    await act(async () => {
      resolveBatchSave({
        scripts: [
          {
            id: 'first-after-back',
            name: first.name,
            protocol: first.protocol,
            version: first.version,
            created_at: '2026-05-17T00:00:00Z',
            script: first,
          },
          {
            id: 'second-after-back',
            name: second.name,
            protocol: second.protocol,
            version: second.version,
            created_at: '2026-05-17T00:00:00Z',
            script: second,
          },
        ],
        count: 2,
      })
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
    expect(apiMock.deleteScript).not.toHaveBeenCalled()
    expect(onImported).toHaveBeenCalledWith({
      scripts: [
        expect.objectContaining({ id: 'first-after-back' }),
        expect.objectContaining({ id: 'second-after-back' }),
      ],
      stayInImportReview: true,
    })
  })

  it('publishes a confirmed batch before source-session cleanup and does so once across navigation', async () => {
    const onImported = vi.fn()
    const onClose = vi.fn()
    const script = {
      name: 'Committed Before Cleanup',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{ name: 'Request', type: 'request', method: 'GET', target: '/' }],
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(executableEnterpriseResult(script))
    apiMock.importEnterpriseArchive.mockResolvedValueOnce(executableEnterpriseResult(script, {
      source_secret_session_id: 'cleanup-after-commit',
      source_secret_session_expires_at: '2099-01-01T00:00:00Z',
    }))
    apiMock.saveEnterpriseArchiveImport.mockResolvedValueOnce({
      count: 1,
      scripts: [{
        id: 'committed-before-cleanup',
        name: script.name,
        protocol: script.protocol,
        version: script.version,
        created_at: '2026-05-17T00:00:00Z',
        script,
      }],
    })
    let resolveDiscard!: () => void
    apiMock.discardImportSecretSession.mockReturnValue(new Promise<void>(resolve => {
      resolveDiscard = resolve
    }))

    await act(async () => root.render(
      <EnterpriseArchiveImport projectId="project-1" onImported={onImported} onClose={onClose} />,
    ))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['zip'], 'cleanup.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)
    await flushPromises()

    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'cleanup-after-commit',
    })
    expect(onImported).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ id: 'committed-before-cleanup' })],
    }))

    await clickButton(findButton(container, 'Back')!)
    await act(async () => {
      root.render(<EnterpriseArchiveImport projectId="project-2" onImported={onImported} onClose={onClose} />)
      await Promise.resolve()
    })
    await act(async () => {
      resolveDiscard()
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(onClose).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenCalledTimes(1)
  })

  it('allocates case-fold-safe script names across archives before the atomic batch save', async () => {
    const files = [
      new File(['alpha'], 'alpha.zip', { type: 'application/zip' }),
      new File(['beta'], 'beta.zip', { type: 'application/zip' }),
    ]
    const resultFor = (file: File) => executableEnterpriseResult({
      name: file.name === 'alpha.zip' ? 'Shared Human Name' : 'shared human name',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{ name: 'Request', type: 'request', method: 'GET', target: '/' }],
    })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => resultFor(file))
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => resultFor(file))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: files })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()

    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [
        expect.objectContaining({ name: 'Shared Human Name' }),
        expect.objectContaining({ name: 'shared human name_2' }),
      ],
    }))
  })

  it('counts stamped missing secrets in the queue only until the inspection answers, as the review does', async () => {
    // The converter stamps the preflight without the project's secret
    // resolver, so the project secret reads as missing; the inspection
    // resolves it against the project and finds nothing unresolved.
    const secretDraft = {
      name: 'Secret archive', version: '1.0.0', protocol: 'http', config: { base_url: 'https://example.test' },
      actions: [{ name: 'Home', type: 'request', method: 'GET', target: '/home', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
      metadata: { import: { source: 'enterprise_script_archive', preserved: {
        server_import_attestation_v1: 'protected:Secret archive',
        replay_preflight: { valid: true, action_count: 1, expected_action_count: 1, data_source_count: 0, parameter_count: 0, required_secrets: ['LOGIN_TOKEN'], missing_secrets: ['LOGIN_TOKEN'], checks: [{ id: 'secrets', label: 'Secret bindings', status: 'warn' }] },
      } } },
    }
    const plain = { name: 'Plain archive', version: '1.0.0', protocol: 'http', config: {}, actions: [{ name: 'Home', type: 'GET', target: 'https://example.test/home' }] }
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => executableEnterpriseResult(file.name === 'secret.zip' ? secretDraft : plain))
    let inspected = false
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      if (!String(input).includes('/scripts/import/repairs/')) return new Response(JSON.stringify({ error: 'not stubbed' }), { status: 404, headers: { 'content-type': 'application/json' } })
      inspected = true
      return new Response(JSON.stringify({
        candidate_id: 'protected:Secret archive', revision: 'protected:Secret archive', before: secretDraft, script: secretDraft, findings: [],
        readiness: { replay_ready: true, promotion_ready: true }, secret_binding_requirements: [],
        fidelity_report: { promotion_status: 'promotable', blockers: [] }, expires_at: '2099-09-19T00:00:00Z',
      }), { status: 200, headers: { 'content-type': 'application/json' } })
    }))
    const outcomes = () => Array.from(container.querySelectorAll('.lr-review-project-picker option')).map(option => option.textContent)
    try {
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await addArchiveFiles(container, [new File(['zip'], 'secret.zip', { type: 'application/zip' }), new File(['zip'], 'plain.zip', { type: 'application/zip' })])
      await clickImportAction(container, 'Validate Only')
      await selectQueueItem(container, 'secret.zip')
      await settle(() => inspected && !container.textContent?.includes('Checking repair requirements'))
      expect(outcomes()).toEqual(['secret.zip — Ready to save', 'plain.zip — Ready to save'])
      // The archive keeps its inspected answer once another one is reviewed.
      await selectQueueItem(container, 'plain.zip')
      expect(outcomes()).toEqual(['secret.zip — Ready to save', 'plain.zip — Ready to save'])
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('updates an earlier script from one archive only when two archives match it in one batch save', async () => {
    const files = [
      new File(['alpha'], 'alpha.zip', { type: 'application/zip' }),
      new File(['beta'], 'beta.zip', { type: 'application/zip' }),
    ]
    const resultFor = (file: File) => ({
      ...executableEnterpriseResult({
        name: file.name === 'alpha.zip' ? 'Login' : 'Login copy',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://api.example.test' },
        actions: [{ name: 'Request', type: 'request', method: 'GET', target: '/' }],
      }),
      existing_scripts: [{
        script_id: 'earlier-login', name: 'Login', updated_at: '2026-10-15T10:00:00Z',
        content_digest: 'digest-login', matches: 1, same_source: true, edited_since_import: false,
      }],
    })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => resultFor(file))
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => resultFor(file))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: files })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()

    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledWith(expect.objectContaining({
      update_targets: [
        { script_id: 'earlier-login', expected_updated_at: '2026-10-15T10:00:00Z', expected_content_digest: 'digest-login' },
        null,
      ],
    }))
  })

  it('holds an archive for review when a bulk save would replace a script changed in APEX', async () => {
    const resultFor = (file: File) => ({
      ...executableEnterpriseResult({
        name: file.name === 'alpha.zip' ? 'Login' : 'Checkout',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://api.example.test' },
        actions: [{ name: 'Request', type: 'request', method: 'GET', target: '/' }],
      }),
      ...(file.name === 'alpha.zip' ? {
        existing_scripts: [{
          script_id: 'earlier-login', name: 'Login', updated_at: '2026-10-15T10:00:00Z',
          matches: 1, same_source: true, edited_since_import: true,
        }],
      } : {}),
    })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => resultFor(file))
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => resultFor(file))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['alpha'], 'alpha.zip', { type: 'application/zip' }), new File(['beta'], 'beta.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()

    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
    const request = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0]
    expect(request.scripts).toEqual([expect.objectContaining({ name: 'Checkout' })])
    expect(request.update_targets).toBeUndefined()
    expect(container.textContent).toContain('alpha.zip — Ready to save')
    expect(container.textContent).toContain('Changed in APEX after it was imported.')
  })

  it('does not validate another queued archive after Back fences a pending validation', async () => {
    const onClose = vi.fn()
    const script = {
      name: 'Validated Script',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{ name: 'Browse', type: 'request', method: 'GET', target: '/' }],
    }
    let resolveFirstValidation!: (value: unknown) => void
    apiMock.validateEnterpriseArchiveImport.mockImplementationOnce(() => new Promise(resolve => {
      resolveFirstValidation = resolve
    }))

    await act(async () => root.render(
      <EnterpriseArchiveImport projectId="project-1" onClose={onClose} />,
    ))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [
          new File(['first'], 'first.zip', { type: 'application/zip' }),
          new File(['second'], 'second.zip', { type: 'application/zip' }),
        ],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      findButton(container, 'Validate 2 Scripts')?.click()
      await Promise.resolve()
    })
    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(1)

    await clickButton(findButton(container, 'Back')!)
    await act(async () => {
      resolveFirstValidation(executableEnterpriseResult(script))
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(onClose).toHaveBeenCalledTimes(1)
    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
  })

  describe('drop zone progress', () => {
    const script = {
      name: 'Validated Script',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{ name: 'Browse', type: 'request', method: 'GET', target: '/' }],
    }
    const zone = () => container.querySelector<HTMLElement>('.lr-dropzone')!
    const zoneStatus = () => zone().querySelector('[data-testid="drop-ingest-overlay"]')?.textContent ?? ''
    const queue = (...names: string[]) => addArchiveFiles(container, names.map(name => new File([name], name, { type: 'application/zip' })))

    it('names the archive being validated in the drop zone and leaves the queue readable', async () => {
      let resolveValidation!: (value: unknown) => void
      apiMock.validateEnterpriseArchiveImport.mockImplementationOnce(() => new Promise(resolve => { resolveValidation = resolve }))
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await queue('first.zip')
      expect(zone().className).not.toContain('is-working')
      expect(zoneStatus()).toBe('')

      await clickImportAction(container, 'Validate Script')
      expect(zone().className).toContain('is-working')
      expect(zoneStatus()).toBe('Validating first.zip…')
      expect(container.querySelector('.drop-ingest-live')?.textContent).toBe('Validating first.zip…')
      // Not a cover: the queued row and its own status stay in the zone.
      expect(zone().querySelector('.lr-file-row strong')?.textContent).toBe('first.zip')
      expect(zone().querySelector('.lr-file-row.validating')).toBeTruthy()

      await act(async () => { resolveValidation(executableEnterpriseResult(script)); await Promise.resolve() })
      await flushPromises()
      expect(container.querySelectorAll('.lr-file-row.validated')).toHaveLength(1)
      expect(zone().className).not.toContain('is-working')
      expect(zoneStatus()).toBe('')
    })

    it('counts the archives in a batch and follows it down to the last one', async () => {
      const resolvers: Array<(value: unknown) => void> = []
      apiMock.validateEnterpriseArchiveImport.mockImplementation(() => new Promise(resolve => { resolvers.push(resolve) }))
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await queue('first.zip', 'second.zip')

      await clickImportAction(container, 'Validate 2 Scripts')
      expect(zoneStatus()).toBe('Validating 2 archives…')

      // Archives are validated one after another, so once the first is done the
      // zone is down to the one still running.
      await act(async () => { resolvers[0](executableEnterpriseResult(script)); await Promise.resolve() })
      await flushPromises()
      expect(container.querySelectorAll('.lr-file-row.validated')).toHaveLength(1)
      expect(zoneStatus()).toBe('Validating second.zip…')

      await act(async () => { resolvers[1](executableEnterpriseResult({ ...script, name: 'Second Script' })); await Promise.resolve() })
      await flushPromises()
      expect(zone().className).not.toContain('is-working')
      expect(zoneStatus()).toBe('')
    })

    it('says converting while validated archives are being converted and saved', async () => {
      const result = executableEnterpriseResult(script)
      apiMock.validateEnterpriseArchiveImport.mockResolvedValue(result)
      let resolveConversion!: (value: unknown) => void
      apiMock.importEnterpriseArchive.mockImplementationOnce(() => new Promise(resolve => { resolveConversion = resolve }))
      await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
      await flushPromises()
      await queue('first.zip', 'second.zip')
      await clickImportAction(container, 'Validate 2 Scripts')
      expect(zoneStatus()).toBe('')

      await act(async () => {
        findButton(container, 'Save Ready Scripts and Continue Importing')?.click()
        await Promise.resolve()
      })
      expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
      expect(zone().className).toContain('is-working')
      expect(zoneStatus()).toBe('Converting and saving 2 archives…')

      await act(async () => { resolveConversion(result); await Promise.resolve() })
    })
  })

  it('continues validating after a queued row is removed while an earlier collection is pending', async () => {
    const firstFile = new File(['alpha'], 'alpha.zip', { type: 'application/zip' })
    const removedFile = new File(['beta'], 'beta.zip', { type: 'application/zip' })
    const lastFile = new File(['gamma'], 'gamma.zip', { type: 'application/zip' })
    let resolveCollection!: (value: unknown) => void
    apiMock.validateEnterpriseArchiveImport.mockImplementation((file: File) => {
      if (file === firstFile) return new Promise(resolve => { resolveCollection = resolve })
      return Promise.resolve(executableEnterpriseResult({
        name: file.name,
        protocol: 'http',
        actions: [{ name: 'Home' }],
      }))
    })
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" initialFiles={[firstFile, removedFile, lastFile]} />))
    await flushPromises()
    await clickImportAction(container, 'Validate Only')
    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(1)

    await clickButton(container.querySelector<HTMLButtonElement>('[aria-label="Remove beta.zip"]')!)
    expect(container.querySelector<HTMLButtonElement>('.lr-import-action-buttons button')?.disabled).toBe(true)
    await act(async () => {
      resolveCollection({ archive_collection: true, archives: [{
        source_name: 'Alpha.USZ',
        response: executableEnterpriseResult({ name: 'Alpha', protocol: 'http', actions: [{ name: 'Home' }] }),
      }] })
    })
    await flushPromises()

    expect(apiMock.validateEnterpriseArchiveImport.mock.calls.map(([file]) => file.name)).toEqual(['alpha.zip', 'gamma.zip'])
    expect(container.querySelectorAll('.lr-file-row')).toHaveLength(2)
    expect(container.querySelectorAll('.lr-file-row.validated')).toHaveLength(2)
    expect(container.querySelectorAll('.lr-file-row.validating')).toHaveLength(0)
    expect(container.textContent).toContain('Alpha.USZ')
    expect(container.textContent).toContain('gamma.zip')
  })

  it('does not convert another queued archive after Back fences a pending conversion', async () => {
    const onClose = vi.fn()
    const script = {
      name: 'Converted Script',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{ name: 'Browse', type: 'request', method: 'GET', target: '/' }],
    }
    const result = executableEnterpriseResult(script)
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(result)
    let resolveFirstConversion!: (value: unknown) => void
    apiMock.importEnterpriseArchive.mockImplementationOnce(() => new Promise(resolve => {
      resolveFirstConversion = resolve
    }))

    await act(async () => root.render(
      <EnterpriseArchiveImport projectId="project-1" onClose={onClose} />,
    ))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [
          new File(['first'], 'first.zip', { type: 'application/zip' }),
          new File(['second'], 'second.zip', { type: 'application/zip' }),
        ],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await act(async () => {
      findButton(container, 'Save Ready Scripts and Continue Importing')?.click()
      await Promise.resolve()
    })
    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)

    await clickButton(findButton(container, 'Back')!)
    await act(async () => {
      resolveFirstConversion(result)
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(onClose).toHaveBeenCalledTimes(1)
    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
    expect(apiMock.createScript).not.toHaveBeenCalled()
  })

  it('auto-saves a converted batch item when its imported credential remains runnable', async () => {
    const onImported = vi.fn()
    const importedScript = {
      name: 'Runnable Enterprise Login',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'Login',
        type: 'request',
        method: 'POST',
        target: '/login',
        body: 'password=imported-runtime-password',
      }],
    }
    apiMock.importEnterpriseArchive.mockResolvedValueOnce(executableEnterpriseResult(importedScript, {
      source_secret_session_id: 'enterprise-auto-source-session',
      secret_binding_requirements: [{
        id: 'login-password',
        path: '/actions/0/body',
        label: 'Login — Password',
        context: 'Form credential',
        suggested_name: 'LOGIN_PASSWORD',
        script_index: 0,
        script_name: importedScript.name,
        destination_value_preserved: true,
      }],
    }))

    await act(async () => root.render(
      <EnterpriseArchiveImport projectId="project-1" onImported={onImported} />,
    ))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['zip-content'], 'login.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)
    await flushPromises()

    expect(apiMock.applySecretBindings).not.toHaveBeenCalled()
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'enterprise-auto-source-session',
    })
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      actions: [expect.objectContaining({ body: 'password=imported-runtime-password' })],
    }), 'project-1', undefined)
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ name: importedScript.name })],
    }))
    expect(container.textContent).not.toContain('Resolve the redacted credential bindings before saving')
  })

  it('saves a reviewed conversion in one click without replacing a preserved imported credential', async () => {
    const importedScript = {
      name: 'Reviewed Enterprise Login',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'Login',
        type: 'request',
        method: 'POST',
        target: '/login',
        body: 'password=imported-runtime-password&user=alice',
      }],
    }
    apiMock.importEnterpriseArchive.mockResolvedValueOnce(executableEnterpriseResult(importedScript, {
      secret_binding_requirements: [{
        id: 'login-password',
        path: '/actions/0/body',
        label: 'Login — Password',
        context: 'Form credential',
        suggested_name: 'LOGIN_PASSWORD',
        script_index: 0,
        script_name: importedScript.name,
        destination_value_preserved: true,
      }],
      parameterization: {
        suggestions: [{
          id: 'parameterize-user',
          kind: 'data_param',
          var_name: 'LOGIN_USER',
          replacement: '{{var.LOGIN_USER}}',
          confidence: 0.9,
          rule_id: 'test',
          rationale: 'Imported username can be parameterized.',
          auto_apply: false,
          high_risk: false,
          pre_applied: false,
        }],
        summary: {
          total: 1,
          by_kind: { data_param: 1 },
          auto_apply_count: 0,
          review_count: 1,
          high_risk_count: 0,
          pre_applied_count: 0,
        },
      },
    }))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['zip-content'], 'reviewed-login.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)
    await flushPromises()

    expect(container.textContent).not.toContain('Review parameterization suggestions before saving')
    expect(apiMock.applySecretBindings).not.toHaveBeenCalled()
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      actions: [expect.objectContaining({
        body: 'password=imported-runtime-password&user=alice',
      })],
    }), 'project-1', undefined)
  })

  it('saves a validated credential-preserving draft before opening the persisted editor', async () => {
    const onEdit = vi.fn()
    const onImported = vi.fn()
    const importedScript = {
      name: 'Validated Enterprise Login',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.test' },
      actions: [{
        name: 'Login',
        type: 'request',
        method: 'POST',
        target: '/login',
        body: 'password=imported-runtime-password',
      }],
    }
    const importResult = executableEnterpriseResult(importedScript, {
      import_draft_expires_at: '2099-07-26T12:30:00Z',
      secret_binding_requirements: [{
        id: 'login-password',
        path: '/actions/0/body',
        label: 'Login — Password',
        context: 'Form credential',
        suggested_name: 'LOGIN_PASSWORD',
        script_index: 0,
        script_name: importedScript.name,
        destination_value_preserved: true,
      }],
    })
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce(importResult)
    apiMock.importEnterpriseArchive.mockResolvedValueOnce(importResult)

    await act(async () => root.render(
      <EnterpriseArchiveImport
        projectId="project-1"
        onImported={onImported}
        onEdit={onEdit}
      />,
    ))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['zip-content'], 'validated-login.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await flushPromises()

    await clickButton(findButton(container, 'Save and open in Visual Editor')!)
    await flushPromises()
    expect(apiMock.applySecretBindings).not.toHaveBeenCalled()
    expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
      actions: [expect.objectContaining({ body: 'password=imported-runtime-password' })],
    }), 'project-1', undefined)
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [expect.objectContaining({ name: importedScript.name })],
    }))
    expect(onEdit).not.toHaveBeenCalled()
  })

  it('reviews bindings for the selected script while migrating the archive-wide source session', async () => {
    const first = {
      name: 'Archive Web', version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: 'Login', type: 'request', method: 'POST', target: '/login', body: 'token=[REDACTED]' }],
    }
    const second = {
      name: 'Archive Database', version: '1.0.0', protocol: 'database', config: { base_url: '', database: { dsn: '[REDACTED]' } },
      actions: [{ name: 'Query', type: 'db_query', target: 'SELECT 1' }],
    }
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      scripts: [first, second], script: first,
      warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [],
      summary: { project_file: 'multi.usr', migration_readiness: { score_pct: 100, blocked: false, summary: 'Ready', policy: { block_statuses: [] } } },
      stats: { total_functions: 2, converted_actions: 2, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
      source_secret_session_id: 'archive-source-session',
      source_secret_session_expires_at: '2099-01-01T00:00:00Z',
      source_secret_migration_allowed: true,
      secret_binding_requirements: [
        { id: 'web-token', path: '/actions/0/body', label: 'Web token', context: 'Login token', suggested_name: 'CREDENTIAL', script_index: 0, script_name: first.name, source_value_available: true },
        { id: 'database-dsn', path: '/config/database/dsn', label: 'Database DSN', context: 'Database credential', suggested_name: 'CREDENTIAL', script_index: 1, script_name: second.name, source_value_available: true },
      ],
    })
    apiMock.applySecretBindings
      .mockResolvedValueOnce({
        script: { ...first, actions: [{ ...first.actions[0], body: 'token={{secret.CREDENTIAL}}' }] },
        secret_binding_requirements: [],
      })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['zip'], 'multi.zip', { type: 'application/zip' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)

    expect(container.textContent).toContain('Credential groups (1)')
    expect(Array.from(container.querySelectorAll<HTMLInputElement>('.secret-binding-review input[type="text"]')).map(input => input.value)).toEqual([
      'CREDENTIAL',
    ])
    await act(async () => { Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Edit credentials')!.click() })
    const migrate = container.querySelector<HTMLInputElement>('.credentials-source-migration input')!
    await act(async () => migrate.click())
    const prepareFirstCredentialLane = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => (
      button.textContent === 'Apply credentials'
    ))
    expect(prepareFirstCredentialLane).toBeDefined()
    await clickButton(prepareFirstCredentialLane!)
    await flushPromises()
    await flushPromises()

    expect(apiMock.migrateImportSecrets).toHaveBeenCalledTimes(1)
    expect(apiMock.migrateImportSecrets).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'archive-source-session',
      secrets: [
        { requirement_id: 'web-token', secret_name: 'CREDENTIAL' },
        { requirement_id: 'database-dsn', secret_name: 'CREDENTIAL_2' },
      ],
    })
    expect(apiMock.applySecretBindings).toHaveBeenNthCalledWith(1, {
      script: first,
      script_index: 0,
      bindings: [{ requirement_id: 'web-token', secret_name: 'CREDENTIAL' }],
    })
    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1)
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled()

    const secondTab = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(
      button => button.getAttribute('aria-label') === `Review generated script ${second.name}`,
    )!
    await act(async () => secondTab.click())
    expect(Array.from(container.querySelectorAll<HTMLInputElement>('.secret-binding-review input[type="text"]')).map(input => input.value)).toEqual([
      'CREDENTIAL_2',
    ])

    apiMock.applySecretBindings.mockRejectedValueOnce(new ApiError(
      'secret binding requirements changed',
      409,
      {
        code: 'secret_binding_requirements_changed',
        secret_binding_requirements: [{
          id: 'database-dsn',
          path: '/config/database/dsn',
          label: 'Database DSN',
          context: 'Database credential',
          suggested_name: 'CREDENTIAL',
          script_index: 1,
          script_name: second.name,
        }],
      },
    ))
    const prepareSecondCredentialLane = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => (
      button.textContent?.includes('Save remaining 2 scripts atomically') || button.textContent?.includes('Prepare Credentials')
    ))
    expect(prepareSecondCredentialLane).toBeDefined()
    await clickButton(prepareSecondCredentialLane!)
    await flushPromises()

    expect(apiMock.applySecretBindings).toHaveBeenNthCalledWith(2, {
      script: second,
      script_index: 1,
      bindings: [{ requirement_id: 'database-dsn', secret_name: 'CREDENTIAL_2' }],
    })
    expect(Array.from(container.querySelectorAll<HTMLInputElement>('.secret-binding-review input[type="text"]')).map(input => input.value)).toEqual([
      'CREDENTIAL_2',
    ])
  })

  it('prepares credentialed generated lanes before one atomic enterprise batch save', async () => {
    const first = {
      name: 'Credentialed Web', version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: 'Login', type: 'request', method: 'POST', target: '/login', body: 'token=[REDACTED]' }],
    }
    const second = {
      name: 'Credentialed Database', version: '1.0.0', protocol: 'database', config: { base_url: '', database: { dsn: '[REDACTED]' } },
      actions: [{ name: 'Query', type: 'db_query', target: 'SELECT 1' }],
    }
    const resolvedFirst = { ...first, actions: [{ ...first.actions[0], body: 'token={{secret.WEB_TOKEN}}' }] }
    const resolvedSecond = { ...second, config: { ...second.config, database: { dsn: '{{secret.DATABASE_DSN}}' } } }
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      scripts: [first, second], script: first,
      warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [],
      summary: { project_file: 'credentialed.usr', migration_readiness: { score_pct: 100, blocked: false, summary: 'Ready', policy: { block_statuses: [] } } },
      stats: { total_functions: 2, converted_actions: 2, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
      source_secret_session_id: 'credentialed-archive-session',
      source_secret_session_expires_at: '2099-01-01T00:00:00Z',
      source_secret_migration_allowed: false,
      secret_binding_requirements: [
        { id: 'web-token', path: '/actions/0/body', label: 'Web token', context: 'Login token', suggested_name: 'WEB_TOKEN', script_index: 0, script_name: first.name },
        { id: 'database-dsn', path: '/config/database/dsn', label: 'Database DSN', context: 'Database credential', suggested_name: 'DATABASE_DSN', script_index: 1, script_name: second.name },
      ],
    })
    apiMock.applySecretBindings
      .mockResolvedValueOnce({ script: resolvedFirst, secret_binding_requirements: [] })
      .mockResolvedValueOnce({ script: resolvedSecond, secret_binding_requirements: [] })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['zip'], 'credentialed.zip', { type: 'application/zip' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)

    const prepareFirst = findButton(container, 'Prepare Credentials for Script 1 of 2')
    expect(prepareFirst).toBeDefined()
    await clickButton(prepareFirst!)
    expect(apiMock.saveEnterpriseArchiveImport).not.toHaveBeenCalled()
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Credentialed Database')

    const atomicSave = findButton(container, 'Save remaining 2 scripts atomically')
    expect(atomicSave).toBeDefined()
    await clickButton(atomicSave!)
    await flushPromises()

    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(2)
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledWith(expect.objectContaining({
      operation_id: expect.stringMatching(/^enterprise-archive-/),
      scripts: [
        expect.objectContaining({ name: resolvedFirst.name, project_id: 'project-1' }),
        expect.objectContaining({ name: resolvedSecond.name, project_id: 'project-1' }),
      ],
    }))
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledTimes(1)
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'credentialed-archive-session',
    })
  })

  it('says an atomic lane save refused for a stale script to update saved nothing, and saves again as a new request', async () => {
    const first = {
      name: 'Credentialed Web', version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: 'Login', type: 'request', method: 'POST', target: '/login', body: 'token=[REDACTED]' }],
    }
    const second = {
      name: 'Credentialed Database', version: '1.0.0', protocol: 'database', config: { base_url: '', database: { dsn: '[REDACTED]' } },
      actions: [{ name: 'Query', type: 'db_query', target: 'SELECT 1' }],
    }
    const resolvedFirst = { ...first, actions: [{ ...first.actions[0], body: 'token={{secret.WEB_TOKEN}}' }] }
    const resolvedSecond = { ...second, config: { ...second.config, database: { dsn: '{{secret.DATABASE_DSN}}' } } }
    const match = { script_id: 'earlier-web', name: 'Credentialed Web', updated_at: '2026-10-15T10:00:00Z', content_digest: 'digest-web', matches: 1, same_source: true, edited_since_import: false }
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      scripts: [first, second], script: first,
      warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [],
      summary: { project_file: 'credentialed.usr', migration_readiness: { score_pct: 100, blocked: false, summary: 'Ready', policy: { block_statuses: [] } } },
      stats: { total_functions: 2, converted_actions: 2, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
      source_secret_session_id: 'credentialed-archive-session',
      source_secret_session_expires_at: '2099-01-01T00:00:00Z',
      source_secret_migration_allowed: false,
      secret_binding_requirements: [
        { id: 'web-token', path: '/actions/0/body', label: 'Web token', context: 'Login token', suggested_name: 'WEB_TOKEN', script_index: 0, script_name: first.name },
        { id: 'database-dsn', path: '/config/database/dsn', label: 'Database DSN', context: 'Database credential', suggested_name: 'DATABASE_DSN', script_index: 1, script_name: second.name },
      ],
      existing_scripts: [match, null],
    })
    apiMock.applySecretBindings
      .mockResolvedValueOnce({ script: resolvedFirst, secret_binding_requirements: [] })
      .mockResolvedValueOnce({ script: resolvedSecond, secret_binding_requirements: [] })
    apiMock.saveEnterpriseArchiveImport.mockRejectedValueOnce(new ApiError('script 1: the script to update changed after review; inspect the source again', 409, {
      error: 'script 1: the script to update changed after review; inspect the source again', code: 'import_update_target_stale', script_index: 0,
    }))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    await addArchiveFiles(container, [new File(['zip'], 'credentialed.zip', { type: 'application/zip' })])
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)
    await clickButton(findButton(container, 'Prepare Credentials for Script 1 of 2')!)
    await clickButton(findButton(container, 'Save remaining 2 scripts atomically')!)
    await flushPromises()

    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
    const refused = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0]
    expect(refused.update_targets).toEqual([{ script_id: 'earlier-web', expected_updated_at: '2026-10-15T10:00:00Z', expected_content_digest: 'digest-web' }, null])
    // A definitive refusal, as on the validated path: nothing to reconcile.
    // No review changes: the archive has no Validate again of its own, so
    // the match is refreshed by validating it from Archive setup.
    expect(container.textContent).toContain('The script imported before that this save updates changed after this review, so nothing was saved. Under Imported before, choose Create a copy, or validate the archive again (Validate Script in Archive setup) to refresh the match, then save.')
    expect(container.querySelector('.lr-file-revalidate')).toBeNull()
    expect(findButton(container, 'Validate Script')).toBeTruthy()
    expect(container.textContent).not.toContain('retrying reuses the same atomic save operation')

    await clickButton(findButton(container, 'Save remaining 2 scripts atomically')!)
    await flushPromises()
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[1][0].operation_id).not.toBe(refused.operation_id)
  })

  it('saves credential-prepared lanes atomically despite optional parameterization suggestions', async () => {
    const first = {
      name: 'Suggested Web', version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: 'Login', type: 'request', method: 'POST', target: '/login?customer_id=42', body: 'token=[REDACTED]' }],
    }
    const second = {
      name: 'Suggested Database', version: '1.0.0', protocol: 'database', config: { base_url: '', database: { dsn: '[REDACTED]' } },
      actions: [{ name: 'Query', type: 'db_query', target: 'SELECT 1' }],
    }
    const resolvedFirst = { ...first, actions: [{ ...first.actions[0], body: 'token={{secret.WEB_TOKEN}}' }] }
    const resolvedSecond = { ...second, config: { ...second.config, database: { dsn: '{{secret.DATABASE_DSN}}' } } }
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      scripts: [first, second], script: first,
      warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [],
      summary: { project_file: 'suggested.usr', migration_readiness: { score_pct: 100, blocked: false, summary: 'Ready', policy: { block_statuses: [] } } },
      stats: { total_functions: 2, converted_actions: 2, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
      secret_binding_requirements: [
        { id: 'web-token', path: '/actions/0/body', label: 'Web token', context: 'Login token', suggested_name: 'WEB_TOKEN', script_index: 0, script_name: first.name },
        { id: 'database-dsn', path: '/config/database/dsn', label: 'Database DSN', context: 'Database credential', suggested_name: 'DATABASE_DSN', script_index: 1, script_name: second.name },
      ],
      parameterization: {
        suggestions: [{
          id: 'pz_customer', kind: 'data_param', script_name: first.name, var_name: 'customer_id', replacement: '{{var.customer_id}}', sample_value: '42',
          confidence: 0.6, rule_id: 'test.customer', rationale: 'Customer identifier may vary by virtual user', auto_apply: false, high_risk: false, pre_applied: false,
          locations: [{ section: 'actions', action_index: 0, action_name: 'Login', field: 'target' }],
        }],
        summary: { total: 1, by_kind: { data_param: 1 }, auto_apply_count: 0, review_count: 1, high_risk_count: 0, pre_applied_count: 0 },
      },
    })
    apiMock.applySecretBindings
      .mockResolvedValueOnce({ script: resolvedFirst, secret_binding_requirements: [] })
      .mockResolvedValueOnce({ script: resolvedSecond, secret_binding_requirements: [] })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    await addArchiveFiles(container, [new File(['zip'], 'suggested.zip', { type: 'application/zip' })])
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)
    await clickButton(findButton(container, 'Prepare Credentials for Script 1 of 2')!)
    await clickButton(findButton(container, 'Save remaining 2 scripts atomically')!)
    await flushPromises()

    expect(container.textContent).not.toContain('Apply or dismiss the archive parameterization review')
    expect(apiMock.applyImportParameterization).not.toHaveBeenCalled()
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledWith(expect.objectContaining({
      scripts: [
        expect.objectContaining({ name: resolvedFirst.name, actions: resolvedFirst.actions }),
        expect.objectContaining({ name: resolvedSecond.name }),
      ],
    }))
  })

  it('does not publish a late credential result after the selected generated script changes', async () => {
    const first = { name: 'Generation A', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'Login', type: 'request', target: '/' }] }
    const second = { name: 'Generation B', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'Browse', type: 'request', target: '/browse' }] }
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      scripts: [first, second], script: first,
      warnings: [], unsupported_elements: [], assumptions: [], review_sections: [], repair_suggestions: [],
      summary: { project_file: 'race.usr', migration_readiness: { score_pct: 100, blocked: false, summary: 'Ready', policy: { block_statuses: [] } } },
      stats: { total_functions: 2, converted_actions: 2, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
      secret_binding_requirements: [{ id: 'auth', path: '/actions/0/headers/Authorization', label: 'Authorization', context: 'Bearer credential', suggested_name: 'API_TOKEN', script_index: 0, script_name: 'Generation A' }],
    })
    let resolveApply: ((value: unknown) => void) | undefined
    apiMock.applySecretBindings.mockReturnValueOnce(new Promise(resolve => { resolveApply = resolve }))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['zip'], 'race.zip', { type: 'application/zip' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)
    const save = findButton(container, 'Save remaining 2 scripts atomically with 1 secret to configure')!
    act(() => save.click())
    await flushPromises()
    expect(apiMock.applySecretBindings).toHaveBeenCalledTimes(1)

    const secondTab = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.getAttribute('aria-label') === 'Review generated script Generation B')!
    await act(async () => secondTab.click())
    await act(async () => {
      resolveApply?.({ script: { ...first, name: 'Resolved A' }, secret_binding_requirements: [] })
      await Promise.resolve()
      await Promise.resolve()
    })

    await clickButton(findButton(container, 'DSL Preview')!)
    expect(container.querySelector('.script-import-review-preview pre')?.textContent).toContain('Generation B')
    expect(container.querySelector('.script-import-review-preview pre')?.textContent).not.toContain('Resolved A')
    expect(apiMock.createScript).not.toHaveBeenCalled()
  })

  it('shows validation credentials and queues focused editor links through safe binding preparation', async () => {
    const onEdit = vi.fn()
    const redactedScript = {
      name: 'Validated Login', version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: 'Login', type: 'request', method: 'POST', target: '/login', body: 'password=[REDACTED]' }],
    }
    const resolvedScript = {
      ...redactedScript,
      actions: [{ ...redactedScript.actions[0], body: 'password={{secret.LOGIN_PASSWORD}}' }],
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
      scripts: [redactedScript], script: redactedScript,
      warnings: [], unsupported_elements: ['web_custom_request'], assumptions: [],
      review_sections: [{
        key: 'unsupported_elements', title: 'Unsupported Source Elements', severity: 'blocker',
        summary: 'Review the unsupported source call.', items: ['web_custom_request'],
      }],
      repair_suggestions: [{
        id: 'unsupported-login', category: 'unsupported', severity: 'blocker', title: 'Review Login',
        description: 'Review the converted login action.', action: 'Open editor', target_action: 'Login',
      }],
      summary: {
        project_file: 'Login.usr', unsupported_function_count: 1,
        migration_readiness: { score_pct: 100, blocked: false, summary: 'Ready', policy: { block_statuses: [] } },
      },
      stats: { total_functions: 1, converted_actions: 1, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
      secret_binding_requirements: [{
        id: 'login-password', path: '/actions/0/body', label: 'Login password', context: 'Form credential',
        suggested_name: 'LOGIN_PASSWORD', script_index: 0, script_name: redactedScript.name,
      }],
    })
    apiMock.applySecretBindings.mockResolvedValueOnce({ script: resolvedScript, secret_binding_requirements: [] })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['zip'], 'validation-login.zip')] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    expect(container.textContent).toContain('Review and resolve')
    expect(container.textContent).toContain('Credential groups (1)')
    expect(findButton(container, 'Open draft in Visual Editor with 1 secret to configure')).toBeDefined()
    const focusedEditorLink = findButton(container, 'Open First Unsupported Action In Editor')
    expect(focusedEditorLink).toBeDefined()
    await clickButton(focusedEditorLink!)

    expect(apiMock.applySecretBindings).toHaveBeenCalledWith({
      script: redactedScript,
      script_index: 0,
      bindings: [{ requirement_id: 'login-password', secret_name: 'LOGIN_PASSWORD' }],
    })
    expect(onEdit).toHaveBeenCalledTimes(1)
    expect(onEdit).toHaveBeenCalledWith(resolvedScript, { targetAction: 'Login' }, expect.any(Function), expect.any(Function))
    expect(JSON.stringify(onEdit.mock.calls[0]?.[0])).not.toContain('[REDACTED]')
  })

  it('shows and switches generated scripts for non-Java multi-script enterprise archive results', async () => {
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
      scripts: [
        {
          name: 'HTTP Flow',
          protocol: 'http',
          actions: [{ name: 'Open Home', type: 'http_request' }],
        },
        {
          name: 'JMS Orders',
          protocol: 'jms-ibmmq',
          actions: [{ name: 'Publish Order', type: 'jms_publish' }],
        },
        {
          name: 'Database Checks',
          protocol: 'database',
          actions: [{ name: 'Select Orders', type: 'db_query' }],
        },
      ],
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        project_file: 'MixedProtocols.usr',
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
      },
      stats: {
        total_functions: 3,
        converted_actions: 3,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })

    await act(async () => {
      root.render(<EnterpriseArchiveImport />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'mixed-protocols.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const outputSelector = container.querySelector('[aria-label="Generated scripts"]') as HTMLElement | null
    expect(outputSelector).not.toBeNull()
    expect(outputSelector?.textContent).toContain('3 scripts')
    expect(outputSelector?.textContent).toContain('HTTP Flow')
    expect(outputSelector?.textContent).toContain('http · 1 actions')
    expect(outputSelector?.textContent).toContain('JMS Orders')
    expect(outputSelector?.textContent).toContain('jms-ibmmq · 1 actions')
    expect(outputSelector?.textContent).toContain('Database Checks')
    expect(outputSelector?.textContent).toContain('database · 1 actions')

    await clickButton(findButton(container, 'DSL Preview')!)
    const preview = () => container.querySelector('.script-import-review-preview pre')?.textContent || ''
    expect(preview()).toContain('"name": "HTTP Flow"')
    expect(preview()).toContain('"protocol": "http"')

    const jmsButton = container.querySelector('button[aria-label="Review generated script JMS Orders"]') as HTMLButtonElement | null
    expect(jmsButton).toBeTruthy()
    if (!jmsButton) {
      return
    }

    await clickButton(jmsButton)

    expect(jmsButton.getAttribute('aria-pressed')).toBe('true')
    expect(preview()).toContain('"name": "JMS Orders"')
    expect(preview()).toContain('"protocol": "jms-ibmmq"')

    const databaseButton = container.querySelector('button[aria-label="Review generated script Database Checks"]') as HTMLButtonElement | null
    expect(databaseButton).toBeTruthy()
    if (!databaseButton) {
      return
    }

    await clickButton(databaseButton)

    expect(databaseButton.getAttribute('aria-pressed')).toBe('true')
    expect(preview()).toContain('"name": "Database Checks"')
    expect(preview()).toContain('"protocol": "database"')
  })

  it('reviews one combined Java Vuser draft and saves it as one authoring session', async () => {
    const onEdit = vi.fn()
    const onImported = vi.fn()
    const combinedJavaDraft = {
      name: 'Combined Java Vuser',
      version: '1.0.0',
      protocol: 'java_vuser',
      init: [{ name: 'Java init', type: 'java_vuser_run', params: { method: 'init' } }],
      actions: [{ name: 'Java action', type: 'java_vuser_run', params: { method: 'action' } }],
      teardown: [{ name: 'Java end', type: 'java_vuser_run', params: { method: 'end' } }],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          source_script_name: 'CombinedJava.usr',
          preserved: {
            fidelity_report: { promotion_status: 'promotable', blockers: [] },
          },
        },
      },
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
      script: combinedJavaDraft,
      scripts: [combinedJavaDraft],
      detected_protocol: {
        canonical_source_protocol: 'java_vuser',
        apexload_protocol: 'java_vuser',
        display_name: 'LoadRunner Java Vuser',
        import_mode: 'external_runner_required',
        confidence: 'high',
        runner_requirement: 'java_vuser_jvm_runner',
        required_evidence: ['Reviewed runner classpath'],
      },
      review_artifact: {
        id: 'java-combined-review',
        title: 'Combined Java Vuser review',
        status: 'external_runner_required',
        protocol: {
          canonical_source_protocol: 'java_vuser',
          apexload_protocol: 'java_vuser',
          import_mode: 'external_runner_required',
          confidence: 'high',
          runner_requirement: 'java_vuser_jvm_runner',
        },
        summary: 'Review the combined Java source order before approval.',
        required_evidence: ['Reviewed runner classpath'],
      },
      fidelity_report: { promotion_status: 'promotable', blockers: [] },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        import_mode: 'external_runner_required',
        fidelity_report: { promotion_status: 'promotable', blockers: [] },
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready for review',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
      },
      stats: {
        total_functions: 3,
        converted_actions: 3,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })

    await act(async () => root.render(
      <EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} onImported={onImported} />,
    ))
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const file = new File(['zip-content'], 'combined-java.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [file] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    expect(container.querySelector('[aria-label="Generated scripts"]')).toBeNull()
    expect(container.textContent).toContain('one combined init/action/end source-order draft')
    expect(container.textContent).toContain('java_vuser_persistent_lifecycle_v1')
    expect(container.textContent).toContain('java_vuser_session_frame_token_v1')
    expect(container.textContent).toContain('Each VUser keeps one JVM and Actions instance')
    expect(container.textContent).not.toContain('persistent per-VUser lifecycle support')
    expect(container.textContent).toContain('Runner: java_vuser_jvm_runner')
    expect(container.textContent).toContain('Save this combined draft as an authoring session, then resume that session to edit and approve it')
    expect(findButton(container, 'Open draft in Visual Editor')).toBeUndefined()
    expect(container.textContent).not.toContain('Open Imported Script In Editor')
    expect(container.textContent).not.toContain('import_promotion_blocked')
    await clickButton(findButton(container, 'DSL Preview')!)
    const preview = container.querySelector('.script-import-review-preview pre')?.textContent || ''
    expect(preview).toContain('"protocol": "java_vuser"')
    expect(preview).toContain('"method": "init"')
    expect(preview).toContain('"method": "action"')
    expect(preview).toContain('"method": "end"')

    const saveButton = findButton(container, 'Save combined Java draft for approval')
    expect(saveButton).toBeDefined()
    await clickButton(saveButton!)

    expect(apiMock.createAuthoringSession).toHaveBeenCalledWith(expect.objectContaining({
      project_id: 'project-1',
      source: 'source_review_artifact',
      idempotency_key: expect.stringMatching(/^enterprise-archive-review:lr-import-[^:]+:1:0$/),
      name: combinedJavaDraft.name,
      draft: combinedJavaDraft,
      review_state: expect.objectContaining({
        review_artifact: expect.objectContaining({ id: 'java-combined-review' }),
      }),
    }))
    const firstIdempotencyKey = apiMock.createAuthoringSession.mock.calls[0]?.[0]?.idempotency_key
    await clickButton(saveButton!)
    expect(apiMock.createAuthoringSession).toHaveBeenCalledTimes(2)
    expect(apiMock.createAuthoringSession.mock.calls[1]?.[0]?.idempotency_key).toBe(firstIdempotencyKey)
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(onEdit).not.toHaveBeenCalled()
    expect(onImported).toHaveBeenCalledTimes(2)
    expect(onImported).toHaveBeenLastCalledWith({
      scripts: [],
      stayInImportReview: true,
    })
    expect(container.textContent).toContain('Combined Java Vuser draft saved as authoring session')
    expect(container.textContent).toContain('0 scripts saved · 1 review session saved · 0 approval sessions queued · 0 drafts awaiting save · 0 archives validated, awaiting save')
    await clickImportAction(container, 'Validate Only')
    expect(container.textContent).toContain('0 scripts saved · 0 review sessions saved · 0 approval sessions queued · 1 draft awaiting save · 1 archive validated, awaiting save')
  })

  const javaDependencyDraft = () => ({
    name: 'Java Dependency Review',
    version: '1.0.0',
    protocol: 'java_vuser',
    config: { java_vuser: { enabled: false, classpath: ['client.jar', 'extra.jar'] } },
    actions: [{ name: 'Java action', type: 'java_vuser_run', params: { method: 'action' } }],
  })
  const javaDependencyResult = () => executableEnterpriseResult(javaDependencyDraft(), {
    detected_protocol: {
      canonical_source_protocol: 'java_vuser', apexload_protocol: 'java_vuser',
      import_mode: 'external_runner_required', confidence: 'high',
    },
    review_artifact: {
      id: 'java-dependency-review', title: 'Java dependency review',
      status: 'external_runner_required', summary: 'Governed source review',
    },
    fidelity_report: { promotion_status: 'promotable', blockers: [] },
  })
  const uploadedJar = {
    entry: 'client.jar', file_name: 'client.jar', sha256: 'a'.repeat(64),
    size_bytes: 14, content_type: 'application/java-archive',
    storage_ref: 'file:///project-scoped-assets/client.jar',
  }
  const attachDependencyJar = async () => {
    const input = container.querySelector<HTMLInputElement>('.java-classpath-resolver input[type="file"]')!
    expect(input).not.toBeNull()
    await act(async () => {
      Object.defineProperty(input, 'files', { configurable: true, value: [new File(['PK synthetic jar'], 'client.jar')] })
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()
  }
  const reviewJavaDependencies = async (onOperationBusyChange?: (busy: boolean) => void) => {
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(javaDependencyResult())
    await act(async () => root.render(<EnterpriseArchiveImport
      projectId="project-1"
      initialFiles={[new File(['zip-content'], 'java-project.zip')]}
      onOperationBusyChange={onOperationBusyChange}
    />))
    await flushPromises()
    await clickImportAction(container, 'Validate Only')
  }

  it('saves uploaded JAR provenance in the authoring draft and changes save identity after removal', async () => {
    apiMock.uploadJavaClasspathJar.mockResolvedValue(uploadedJar)
    await reviewJavaDependencies()
    await attachDependencyJar()
    expect(apiMock.uploadJavaClasspathJar).toHaveBeenCalledWith(expect.any(String), expect.any(File), {
      project_id: 'project-1', entry: 'client.jar',
    })
    expect(container.textContent).toContain('1/2 attached')
    await clickButton(findButton(container, 'Save combined Java draft for approval')!)
    const saved = apiMock.createAuthoringSession.mock.calls[0][0]
    // These are the exact fields used when the saved session is reopened and
    // the governed runner materializes its project-scoped JAR capability.
    expect(saved.draft.config.java_vuser.classpath_assets).toEqual([uploadedJar])
    expect(saved.draft.config.java_vuser.classpath).toEqual(['client.jar', 'extra.jar'])
    expect(saved.draft.config.java_vuser.enabled).toBe(false)
    expect(container.textContent).toContain('1 review session saved')
    await clickButton(container.querySelector<HTMLButtonElement>('.java-classpath-resolver .chip-remove')!)
    expect(container.textContent).toContain('0/2 attached')
    expect(container.textContent).toContain('0 review sessions saved')
    await clickButton(findButton(container, 'Save combined Java draft for approval')!)
    const afterRemoval = apiMock.createAuthoringSession.mock.calls[1][0]
    expect(afterRemoval.draft.config.java_vuser.classpath_assets).toEqual([])
    expect(afterRemoval.idempotency_key).not.toBe(saved.idempotency_key)
    await clickButton(findButton(container, 'Save combined Java draft for approval')!)
    expect(apiMock.createAuthoringSession.mock.calls[2][0]).toEqual(afterRemoval)
    expect(apiMock.saveEnterpriseArchiveImport).not.toHaveBeenCalled()
  })

  it('blocks saves and source mutation until a dependency upload settles', async () => {
    let finishUpload: (value: typeof uploadedJar) => void = () => {}
    apiMock.uploadJavaClasspathJar.mockImplementationOnce(() => new Promise(resolve => { finishUpload = resolve }))
    const onBusy = vi.fn()
    await reviewJavaDependencies(onBusy)
    await attachDependencyJar()
    const save = findButton(container, 'Save combined Java draft for approval')!
    expect(save.disabled).toBe(true)
    expect(findButton(container, 'Attach Required Files')?.disabled).toBe(true)
    expect(container.querySelector<HTMLInputElement>('.java-classpath-resolver input[type="file"]')?.disabled).toBe(true)
    expect(onBusy).toHaveBeenLastCalledWith(true)
    await clickButton(save)
    expect(apiMock.createAuthoringSession).not.toHaveBeenCalled()
    await act(async () => finishUpload(uploadedJar))
    await flushPromises()
    expect(findButton(container, 'Save combined Java draft for approval')?.disabled).toBe(false)
    expect(onBusy).toHaveBeenLastCalledWith(false)
  })

  it('does not attach a stale upload result after switching projects', async () => {
    let finishUpload: (value: typeof uploadedJar) => void = () => {}
    apiMock.uploadJavaClasspathJar.mockImplementationOnce(() => new Promise(resolve => { finishUpload = resolve }))
    await reviewJavaDependencies()
    await attachDependencyJar()
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-2" />))
    await flushPromises()
    await act(async () => finishUpload(uploadedJar))
    await flushPromises()
    await clickImportAction(container, 'Validate Only')
    expect(container.textContent).toContain('0/2 attached')
    expect(container.textContent).not.toContain('The import review changed during upload')
    await clickButton(findButton(container, 'Save combined Java draft for approval')!)
    const saved = apiMock.createAuthoringSession.mock.calls[0][0]
    expect(saved.project_id).toBe('project-2')
    expect(saved.draft.config.java_vuser.classpath_assets).toBeUndefined()
  })

  it('directs a standalone dependency bundle to its Java project and saves review evidence without a library script', async () => {
    const inventory = {
      contract: 'apexload.java-dependency-inventory.v1', classification: 'java_dependency_bundle',
      runtime_provisioned: false, counts: { jars: 1, classes: 1, executables: 1 },
      files: [{ source_path: 'client.jar', role: 'jar', size_bytes: 12, sha256: 'a'.repeat(64) }],
    }
    const artifact = { id: 'dependency-only', title: 'Java dependencies', status: 'review_only',
      summary: 'Source dependency evidence', metadata: { java_dependency_inventory: inventory } }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue({
      scripts: [], review_artifact: artifact, warnings: [], unsupported_elements: [], assumptions: [],
      review_sections: [], repair_suggestions: [], summary: {}, stats: {},
    })
    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1"
      initialFiles={[new File(['zip-content'], 'dependencies.zip')]} />))
    await flushPromises()
    await clickImportAction(container, 'Validate Only')
    expect(container.textContent).toContain('Java dependencies without a script project')
    expect(container.textContent).toContain('Attach this ZIP under Required Files')
    expect(container.textContent).toContain('1 JARs')
    await clickButton(findButton(container, 'Save dependency review')!)
    const saved = apiMock.createAuthoringSession.mock.calls[0][0]
    expect(saved.draft.actions).toEqual([])
    expect(saved.review_state.review_artifact.metadata.java_dependency_inventory).toEqual(inventory)
    expect(container.textContent).toContain('Dependency review saved as authoring session')
    expect(container.textContent).toContain('0 scripts saved')
    expect(apiMock.saveEnterpriseArchiveImport).not.toHaveBeenCalled()
  })

  it('saves the credential-bound combined Java draft instead of the stale redacted review', async () => {
    const redactedDraft = {
      name: 'Credentialed Combined Java Vuser',
      version: '1.0.0',
      protocol: 'java_vuser',
      config: { base_url: '' },
      actions: [{
        name: 'Java action',
        type: 'java_vuser_run',
        target: 'Actions',
        params: { method: 'action', password: '[REDACTED]' },
      }],
    }
    const resolvedDraft = {
      ...redactedDraft,
      actions: [{
        ...redactedDraft.actions[0],
        params: { method: 'action', password: '{{secret.JAVA_PASSWORD}}' },
      }],
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
      script: redactedDraft,
      scripts: [redactedDraft],
      detected_protocol: {
        canonical_source_protocol: 'java_vuser',
        apexload_protocol: 'java_vuser',
        display_name: 'LoadRunner Java Vuser',
        import_mode: 'external_runner_required',
        confidence: 'high',
        runner_requirement: 'java_vuser_jvm_runner',
      },
      review_artifact: {
        id: 'java-credential-review',
        title: 'Credentialed combined Java Vuser review',
        status: 'external_runner_required',
        protocol: {
          canonical_source_protocol: 'java_vuser',
          apexload_protocol: 'java_vuser',
          import_mode: 'external_runner_required',
          confidence: 'high',
          runner_requirement: 'java_vuser_jvm_runner',
        },
        summary: 'Review and approve the combined Java draft.',
      },
      fidelity_report: { promotion_status: 'promotable', blockers: [] },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        import_mode: 'external_runner_required',
        fidelity_report: { promotion_status: 'promotable', blockers: [] },
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready for review',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
      secret_binding_requirements: [{
        id: 'java-password',
        path: '/actions/0/params/password',
        label: 'Java password',
        context: 'Java Vuser credential',
        suggested_name: 'JAVA_PASSWORD',
        script_index: 0,
        script_name: redactedDraft.name,
      }],
      source_secret_session_id: 'java-source-secrets',
      source_secret_session_expires_at: '2026-05-17T01:00:00Z',
      source_secret_migration_allowed: false,
    })
    apiMock.applySecretBindings.mockResolvedValueOnce({
      script: resolvedDraft,
      secret_binding_requirements: [],
    })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [
          new File(['zip-content'], 'credentialed-java.zip', { type: 'application/zip' }),
          new File(['unrelated'], 'unrelated.zip', { type: 'application/zip' }),
        ],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    const removeUnrelated = container.querySelector('[aria-label="Remove unrelated.zip"]') as HTMLButtonElement
    await act(async () => {
      removeUnrelated.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled()

    const saveButton = findButton(container, 'Save combined Java draft for approval with 1 secret to configure')
    expect(saveButton).toBeDefined()
    await clickButton(saveButton!)
    await flushPromises()

    expect(apiMock.applySecretBindings).toHaveBeenCalledWith({
      script: redactedDraft,
      script_index: 0,
      bindings: [{ requirement_id: 'java-password', secret_name: 'JAVA_PASSWORD' }],
    })
    expect(apiMock.createAuthoringSession).toHaveBeenCalledTimes(1)
    expect(apiMock.createAuthoringSession).toHaveBeenCalledWith(expect.objectContaining({
      project_id: 'project-1',
      source: 'source_review_artifact',
      draft: resolvedDraft,
    }))
    expect(JSON.stringify(apiMock.createAuthoringSession.mock.calls[0]?.[0])).not.toContain('[REDACTED]')
  })

  it('keeps an active review-artifact save locked when an unrelated queued archive is removed', async () => {
    const onImported = vi.fn()
    const onClose = vi.fn()
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue({
      detected_protocol: {
        canonical_source_protocol: 'sap_gui',
        apexload_protocol: 'sap_gui',
        display_name: 'SAP GUI',
        import_mode: 'external_runner_required',
        confidence: 'high',
        runner_requirement: 'sap_gui_runner',
      },
      review_artifact: {
        id: 'sap-review',
        title: 'SAP GUI review artifact',
        status: 'external_runner_required',
        protocol: {
          canonical_source_protocol: 'sap_gui',
          apexload_protocol: 'sap_gui',
          import_mode: 'external_runner_required',
          confidence: 'high',
          runner_requirement: 'sap_gui_runner',
        },
        summary: 'Review the external-runner requirements.',
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        import_mode: 'external_runner_required',
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready for review',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
      },
      stats: {
        total_functions: 1,
        converted_actions: 0,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 1,
      },
    })
    let resolveSave: ((session: {
      id: string
      name: string
      source: string
      status: string
      created_at: string
      updated_at: string
      last_accessed_at: string
    }) => void) | undefined
    apiMock.createAuthoringSession.mockReturnValueOnce(new Promise(resolve => {
      resolveSave = resolve
    }))

    await act(async () => root.render(
      <EnterpriseArchiveImport
        projectId="project-1"
        onImported={onImported}
        onClose={onClose}
      />,
    ))
    await flushPromises()
    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [
          new File(['alpha'], 'alpha.zip', { type: 'application/zip' }),
          new File(['beta'], 'beta.zip', { type: 'application/zip' }),
        ],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    const saveButton = findButton(container, 'Save review artifact')
    expect(saveButton).toBeDefined()
    await act(async () => {
      saveButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(apiMock.createAuthoringSession).toHaveBeenCalledTimes(1)

    const betaRow = Array.from(container.querySelectorAll<HTMLElement>('.lr-file-row'))
      .find(row => row.textContent?.includes('beta.zip'))
    expect(betaRow).toBeDefined()
    const betaSelect = betaRow?.querySelector<HTMLButtonElement>('.lr-file-row-select')
    await act(async () => {
      betaSelect?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(findButton(container, 'Saving review artifact')).toBeUndefined()
    expect(findButton(container, 'Save review artifact')).toBeDefined()

    const alphaRow = Array.from(container.querySelectorAll<HTMLElement>('.lr-file-row'))
      .find(row => row.textContent?.includes('alpha.zip'))
    const alphaSelect = alphaRow?.querySelector<HTMLButtonElement>('.lr-file-row-select')
    await act(async () => {
      alphaSelect?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const removeUnrelated = container.querySelector('[aria-label="Remove beta.zip"]') as HTMLButtonElement
    await act(async () => {
      removeUnrelated.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const savingButton = findButton(container, 'Saving review artifact')
    expect(savingButton?.disabled).toBe(true)
    savingButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    expect(apiMock.createAuthoringSession).toHaveBeenCalledTimes(1)

    await clickButton(findButton(container, 'Back')!)
    expect(onClose).toHaveBeenCalledTimes(1)

    await act(async () => {
      resolveSave?.({
        id: 'review-session',
        name: 'SAP GUI review artifact',
        source: 'source_review_artifact',
        status: 'reviewing',
        created_at: '2026-05-17T00:00:00Z',
        updated_at: '2026-05-17T00:00:00Z',
        last_accessed_at: '2026-05-17T00:00:00Z',
      })
    })
    await flushPromises()
    expect(onImported).toHaveBeenCalledWith({
      scripts: [],
      stayInImportReview: true,
    })
    expect(container.textContent).not.toContain('Review artifact saved as authoring session')
    expect(container.textContent).toContain('0 review sessions saved')
  })

  it('keeps a converted-script save marked in flight when an unrelated queued archive is removed', async () => {
    const onImported = vi.fn()
    const draft = {
      name: 'Alpha Draft',
      version: '1.0.0',
      protocol: 'http',
      actions: [{ name: 'A', type: 'request', method: 'GET', target: '/a' }],
    }
    // A script imported before and changed in APEX since keeps the batch
    // conversion from auto-saving, so the lane is saved through the review
    // panel instead. (Optional parameterization suggestions no longer hold it.)
    apiMock.importEnterpriseArchive.mockResolvedValue(executableEnterpriseResult(draft, {
      existing_scripts: [{
        script_id: 'earlier-alpha', name: draft.name, updated_at: '2026-10-15T10:00:00Z',
        matches: 1, same_source: true, edited_since_import: true,
      }],
    }))
    let resolveCreate: ((script: Record<string, unknown>) => void) | undefined
    apiMock.createScript.mockImplementationOnce(() => new Promise(resolve => {
      resolveCreate = resolve as (script: Record<string, unknown>) => void
    }))

    await act(async () => root.render(<EnterpriseArchiveImport onImported={onImported} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [
          new File(['alpha'], 'alpha.zip', { type: 'application/zip' }),
          new File(['beta'], 'beta.zip', { type: 'application/zip' }),
        ],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()
    expect(apiMock.createScript).not.toHaveBeenCalled()

    await act(async () => {
      findButton(container, 'Save to script library')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(findButton(container, 'Saving…')).toBeDefined()

    const removeUnrelated = container.querySelector('[aria-label="Remove beta.zip"]') as HTMLButtonElement
    await act(async () => {
      removeUnrelated.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // The POST for alpha is still running, so the save action must stay locked
    // instead of reverting to a clickable "Save to script library".
    const savingButton = findButton(container, 'Saving…')
    expect(savingButton?.disabled).toBe(true)
    savingButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    expect(apiMock.createScript).toHaveBeenCalledTimes(1)

    await act(async () => {
      resolveCreate?.({
        id: 'saved-script',
        name: draft.name,
        protocol: 'http',
        version: '1.0.0',
        created_at: '2026-05-17T00:00:00Z',
        script: draft,
      })
    })
    await flushPromises()
    expect(container.textContent).toContain('Saved Alpha Draft to the script library')
  })

  it('skips only the removed archive when a queued row is removed mid-conversion', async () => {
    const firstFile = new File(['alpha'], 'alpha.zip', { type: 'application/zip' })
    const removedFile = new File(['beta'], 'beta.zip', { type: 'application/zip' })
    const lastFile = new File(['gamma'], 'gamma.zip', { type: 'application/zip' })
    let resolveFirstImport: (() => void) | undefined
    apiMock.importEnterpriseArchive.mockImplementation((file: File) => {
      const conversion = {
        script: {
          name: file.name.replace(/\.zip$/i, ''),
          protocol: 'http',
          actions: [{ name: 'Homepage' }],
        },
        warnings: [],
        unsupported_elements: [],
        assumptions: [],
        review_sections: [],
        repair_suggestions: [],
        summary: { project_file: file.name, unsupported_function_count: 0 },
        stats: { total_functions: 1, converted_actions: 1, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
      }
      if (file === firstFile) {
        return new Promise(resolve => {
          resolveFirstImport = () => resolve(conversion)
        })
      }
      return Promise.resolve(conversion)
    })

    await act(async () => root.render(<EnterpriseArchiveImport />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [firstFile, removedFile, lastFile],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    await act(async () => {
      findButton(container, 'Save Ready Scripts and Continue Importing')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await Promise.resolve()
    })
    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)

    const removeBeta = container.querySelector('[aria-label="Remove beta.zip"]') as HTMLButtonElement
    await act(async () => {
      removeBeta.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    // Removing one queued row must not look like the batch ended: the run is
    // still in flight, so the queue actions stay locked.
    const queueActions = Array.from(container.querySelectorAll<HTMLButtonElement>('.lr-import-action-buttons button, .script-import-review-actions button'))
    expect(queueActions.length).toBeGreaterThan(1)
    expect(queueActions.every(button => button.disabled)).toBe(true)
    expect(container.textContent).toContain('Processing')

    await act(async () => {
      resolveFirstImport?.()
    })
    await flushPromises()
    await flushPromises()

    // gamma is queued behind the removed row and must still be converted.
    expect(apiMock.importEnterpriseArchive.mock.calls.map(call => (call[0] as File).name)).toEqual(['alpha.zip', 'gamma.zip'])
    expect(apiMock.createScript).toHaveBeenCalledTimes(2)
    expect(container.textContent).toContain('Converted and saved 2 scripts to the library; 1 archive skipped')
  })

  it('keeps a fidelity-blocked combined Java Vuser draft in review instead of offering approval', async () => {
    const blockedJavaDraft = {
      name: 'Blocked Combined Java Vuser',
      version: '1.0.0',
      protocol: 'java_vuser',
      actions: [{ name: 'Java action', type: 'java_vuser_run', params: { method: 'action' } }],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          preserved: {
            fidelity_report: {
              promotion_status: 'blocked',
              blockers: ['Selected Actions class has no public zero-argument action method.'],
            },
          },
        },
      },
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
      script: blockedJavaDraft,
      scripts: [blockedJavaDraft],
      detected_protocol: {
        canonical_source_protocol: 'java_vuser',
        apexload_protocol: 'java_vuser',
        display_name: 'LoadRunner Java Vuser',
        import_mode: 'external_runner_required',
        confidence: 'high',
        runner_requirement: 'java_vuser_jvm_runner',
      },
      review_artifact: {
        id: 'java-blocked-review',
        title: 'Blocked combined Java Vuser review',
        status: 'external_runner_required',
        protocol: {
          canonical_source_protocol: 'java_vuser',
          apexload_protocol: 'java_vuser',
          import_mode: 'external_runner_required',
          confidence: 'high',
          runner_requirement: 'java_vuser_jvm_runner',
        },
        summary: 'Resolve the selected lifecycle blocker.',
      },
      fidelity_report: {
        promotion_status: 'blocked',
        blockers: ['Selected Actions class has no public zero-argument action method.'],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [{
        id: 'protocol:java-vuser-fidelity',
        category: 'protocol',
        severity: 'blocker',
        title: 'Resolve combined Java Vuser fidelity blockers',
        description: 'The draft is not ready for authoring approval.',
        action: 'Resolve every named fidelity blocker.',
      }],
      summary: {
        import_mode: 'external_runner_required',
        fidelity_report: {
          promotion_status: 'blocked',
          blockers: ['Selected Actions class has no public zero-argument action method.'],
        },
        migration_readiness: {
          score_pct: 50,
          blocked: false,
          summary: 'Review required',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const file = new File(['zip-content'], 'blocked-java.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [file] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    expect(container.textContent).toContain('fidelity blockers must be resolved before authoring approval')
    expect(container.textContent).toContain('Fidelity blocker: Selected Actions class has no public zero-argument action method.')
    expect(findButton(container, 'Save combined Java draft for approval')).toBeUndefined()
    const saveReview = findButton(container, 'Save review artifact instead')
    expect(saveReview).toBeDefined()
    await clickButton(saveReview!)

    expect(apiMock.createAuthoringSession).toHaveBeenCalledWith(expect.objectContaining({
      project_id: 'project-1',
      source: 'source_review_artifact',
      draft: blockedJavaDraft,
    }))
    expect(container.textContent).toContain('Combined Java Vuser review artifact saved as authoring session')
  })

  // Shared by the required-files attachment tests below: a Java Vuser validation
  // response blocked on an unresolved superclass, which is what drives the
  // "Required Files To Resolve Fidelity Blockers" panel.
  const mockBlockedJavaSuperclassValidation = () => {
    const unresolvedSuperclassBlocker = 'Java runner class Action extends unresolved superclass BasicClient; upload the exact superclass source so construction and lifecycle semantics can be verified before promotion.'
    const blockedJavaDraft = {
      name: 'Blocked Combined Java Vuser',
      version: '1.0.0',
      protocol: 'java_vuser',
      actions: [{ name: 'Java action', type: 'java_vuser_run', params: { method: 'action' } }],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          preserved: {
            fidelity_report: {
              promotion_status: 'blocked',
              blockers: [unresolvedSuperclassBlocker],
            },
          },
        },
      },
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue({
      script: blockedJavaDraft,
      scripts: [blockedJavaDraft],
      detected_protocol: {
        canonical_source_protocol: 'java_vuser',
        apexload_protocol: 'java_vuser',
        display_name: 'LoadRunner Java Vuser',
        import_mode: 'external_runner_required',
        confidence: 'high',
        runner_requirement: 'java_vuser_jvm_runner',
      },
      review_artifact: {
        id: 'java-blocked-review',
        title: 'Blocked combined Java Vuser review',
        status: 'external_runner_required',
        protocol: {
          canonical_source_protocol: 'java_vuser',
          apexload_protocol: 'java_vuser',
          import_mode: 'external_runner_required',
          confidence: 'high',
          runner_requirement: 'java_vuser_jvm_runner',
        },
        summary: 'Resolve the selected lifecycle blocker.',
      },
      fidelity_report: {
        promotion_status: 'blocked',
        blockers: [unresolvedSuperclassBlocker],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        import_mode: 'external_runner_required',
        fidelity_report: {
          promotion_status: 'blocked',
          blockers: [unresolvedSuperclassBlocker],
        },
        migration_readiness: {
          score_pct: 50,
          blocked: false,
          summary: 'Review required',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
      },
      stats: { total_functions: 1, converted_actions: 1, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
    })
  }

  it('renames Java sources attached as .txt so they resolve the blocked superclass', async () => {
    // Corporate mail gateways strip .java attachments, so operators send the
    // superclass as BasicClient.java.txt. The archive importer performs the
    // authoritative rename server-side; the picker mirrors it so the required
    // files panel reflects the resolved name before re-validation.
    mockBlockedJavaSuperclassValidation()

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const zipFile = new File(['zip-content'], 'blocked-java.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [zipFile] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    expect(container.textContent).toContain('BasicClient (BasicClient.java) - missing')

    const supplementalInput = container.querySelector('input[accept*=".java"]') as HTMLInputElement
    const textFile = new File(['public class BasicClient {}'], 'BasicClient.java.txt', { type: 'text/plain' })
    await act(async () => {
      Object.defineProperty(supplementalInput, 'files', { configurable: true, value: [textFile] })
      supplementalInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    await clickImportAction(container, 'Validate Only')
    const validationCalls = apiMock.validateEnterpriseArchiveImport.mock.calls
    expect(validationCalls[validationCalls.length - 1]?.[1]).toEqual(expect.objectContaining({
      supplemental_files: [expect.objectContaining({ name: 'BasicClient.java' })],
    }))
    expect(container.textContent).toContain('BasicClient (BasicClient.java) - attached')
  })

  it('bounds how much of a .txt attachment it sniffs for Java', async () => {
    // The 256 KiB sniff cap is load-bearing, not cosmetic: the block-comment
    // masking pass is quadratic on input carrying many `/*` with no closing
    // `*/`, so an uncapped multi-megabyte attachment blocks the main thread for
    // tens of seconds. This pins the resulting boundary — a declaration sitting
    // past the cap is deliberately not detected — and matches the identical cap
    // in pkg/convert/enterprisearchive. Deleting the cap makes this fail.
    mockBlockedJavaSuperclassValidation()

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const zipFile = new File(['zip-content'], 'blocked-java.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [zipFile] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    const beyondCap = '/* license */\n'.repeat(25000) + 'public class BasicClient extends Object {}'
    expect(beyondCap.length).toBeGreaterThan(256 * 1024)
    const supplementalInput = container.querySelector('input[accept*=".java"]') as HTMLInputElement
    await act(async () => {
      Object.defineProperty(supplementalInput, 'files', {
        configurable: true,
        value: [new File([beyondCap], 'BasicClient.java.txt', { type: 'text/plain' })],
      })
      supplementalInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    await clickImportAction(container, 'Validate Only')
    const validationCalls = apiMock.validateEnterpriseArchiveImport.mock.calls
    expect(validationCalls[validationCalls.length - 1]?.[1]).toEqual(expect.objectContaining({
      supplemental_files: [expect.objectContaining({ name: 'BasicClient.java.txt' })],
    }))
  })

  it.each([
    ['prose naming a class', 'notes.txt', 'Handover notes\nThe class Actions {see listing} uses lrapi helpers.'],
    ['a C enum', 'helper.txt', 'enum Status { OK, FAIL };'],
    ['a javascript class', 'app.txt', 'class Foo extends Bar {\n  run() {}\n}\n'],
    ['a css rule', 'style.txt', '.class Foo { color: red; }'],
    // Pins the client first-line gate: the quoted listing matches the
    // modifier-qualified declaration regex, so only the file-must-begin-like-
    // Java rule stops it. Because the client renames BEFORE upload and the
    // server trusts .java names without re-sniffing, a client-only miss here
    // smuggles prose past every server-side protection.
    ['a note quoting a class listing', 'handover.txt', 'Handover notes for the payments harness.\n\nThe runner class is shown below for reference:\n\npublic class Actions extends BasicClient {\n  public int action() { return 0; }\n}\n\nContact the perf team before changing it.'],
  ])('does not rename %s to .java', async (_label, fileName, content) => {
    // A bare `class <Ident> {` is not evidence of Java. Accepting it renamed
    // prose and data files, which on the backend polluted the immutable source
    // manifest the approval evidence binds to.
    mockBlockedJavaSuperclassValidation()

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const zipFile = new File(['zip-content'], 'blocked-java.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [zipFile] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    const supplementalInput = container.querySelector('input[accept*=".java"]') as HTMLInputElement
    await act(async () => {
      Object.defineProperty(supplementalInput, 'files', {
        configurable: true,
        value: [new File([content], fileName, { type: 'text/plain' })],
      })
      supplementalInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    await clickImportAction(container, 'Validate Only')
    const validationCalls = apiMock.validateEnterpriseArchiveImport.mock.calls
    expect(validationCalls[validationCalls.length - 1]?.[1]).toEqual(expect.objectContaining({
      supplemental_files: [expect.objectContaining({ name: fileName })],
    }))
  })

  it('does not rename a .txt attachment on a non-Java import', async () => {
    // The rename must be scoped to Java imports, mirroring the server's
    // archiveHasJavaSourceSignal. Renaming unconditionally hands the server a
    // file already named .java, which by itself satisfies that server gate and
    // diverts a non-Java archive into the Java converter with its recorded
    // workload discarded.
    const httpDraft = {
      name: 'Recorded Web Flow',
      version: '1.0.0',
      protocol: 'http',
      actions: [{ name: 'GET home', type: 'http_request', target: 'https://example.com/' }],
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue({
      script: httpDraft,
      scripts: [httpDraft],
      detected_protocol: {
        canonical_source_protocol: 'web_http_html',
        apexload_protocol: 'http',
        display_name: 'LoadRunner Web (HTTP/HTML)',
        import_mode: 'executable',
        confidence: 'high',
      },
      fidelity_report: { promotion_status: 'promotable', blockers: [] },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: { import_mode: 'executable' },
      stats: { total_functions: 1, converted_actions: 1, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
    })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const zipFile = new File(['zip-content'], 'web-archive.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [zipFile] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    // Content that WOULD be renamed inside a Java import.
    const note = new File(
      ['package com.acme;\n\npublic class Actions {\n  public int action() { return 0; }\n}\n'],
      'Actions.txt',
      { type: 'text/plain' },
    )
    const supplementalInput = container.querySelector('input[accept*=".java"]') as HTMLInputElement
    await act(async () => {
      Object.defineProperty(supplementalInput, 'files', { configurable: true, value: [note] })
      supplementalInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    await clickImportAction(container, 'Validate Only')
    const validationCalls = apiMock.validateEnterpriseArchiveImport.mock.calls
    expect(validationCalls[validationCalls.length - 1]?.[1]).toEqual(expect.objectContaining({
      supplemental_files: [expect.objectContaining({ name: 'Actions.txt' })],
    }))
  })

  it('preserves the original bytes when renaming a .txt source', async () => {
    // The rename must change only the NAME. Rebuilding the upload from
    // file.text() re-encodes a UTF-8-with-replacement decode, silently
    // corrupting every non-UTF-8 byte — and windows-1252 was the default
    // encoding for Windows-authored LoadRunner Java sources (0xE9 for é).
    mockBlockedJavaSuperclassValidation()

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const zipFile = new File(['zip-content'], 'blocked-java.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [zipFile] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    // ASCII Java that passes the sniff, with one windows-1252 byte (0xE9, é)
    // inside a string literal.
    const ascii = 'public class BasicClient {\n  String label = "caf';
    const tail = '";\n}\n'
    const bytes = new Uint8Array(ascii.length + 1 + tail.length)
    for (let i = 0; i < ascii.length; i++) bytes[i] = ascii.charCodeAt(i)
    bytes[ascii.length] = 0xe9
    for (let i = 0; i < tail.length; i++) bytes[ascii.length + 1 + i] = tail.charCodeAt(i)

    const supplementalInput = container.querySelector('input[accept*=".java"]') as HTMLInputElement
    await act(async () => {
      Object.defineProperty(supplementalInput, 'files', {
        configurable: true,
        value: [new File([bytes], 'BasicClient.java.txt', { type: 'text/plain' })],
      })
      supplementalInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    await clickImportAction(container, 'Validate Only')
    const validationCalls = apiMock.validateEnterpriseArchiveImport.mock.calls
    const sent = (validationCalls[validationCalls.length - 1]?.[1]?.supplemental_files as File[])?.[0]
    expect(sent?.name).toBe('BasicClient.java')
    const sentBytes = new Uint8Array(await sent.arrayBuffer())
    // The renamed upload must carry the raw 0xE9, not the UTF-8 replacement
    // sequence EF BF BD a text round-trip would produce.
    expect(sentBytes[ascii.length]).toBe(0xe9)
    expect(sentBytes.length).toBe(bytes.length)
  })

  it('still attaches the batch when one file cannot be read', async () => {
    // An unguarded Promise.all rejected the whole batch on a single unreadable
    // file: nothing was attached and no error was shown.
    mockBlockedJavaSuperclassValidation()

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const zipFile = new File(['zip-content'], 'blocked-java.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [zipFile] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    const unreadable = new File(['x'], 'Broken.java.txt', { type: 'text/plain' })
    Object.defineProperty(unreadable, 'text', {
      value: () => Promise.reject(new Error('NotReadableError')),
    })
    const good = new File(['public class BasicClient {}'], 'BasicClient.java', { type: 'text/plain' })

    const supplementalInput = container.querySelector('input[accept*=".java"]') as HTMLInputElement
    await act(async () => {
      Object.defineProperty(supplementalInput, 'files', { configurable: true, value: [unreadable, good] })
      supplementalInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    await clickImportAction(container, 'Validate Only')
    const validationCalls = apiMock.validateEnterpriseArchiveImport.mock.calls
    const sent = validationCalls[validationCalls.length - 1]?.[1]?.supplemental_files as File[] | undefined
    // Both files survive; the unreadable one keeps its original name.
    expect(sent?.map(file => file.name).sort()).toEqual(['BasicClient.java', 'Broken.java.txt'])
  })

  it('leaves non-Java .txt attachments named as they were', async () => {
    mockBlockedJavaSuperclassValidation()

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const zipFile = new File(['zip-content'], 'blocked-java.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [zipFile] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    const supplementalInput = container.querySelector('input[accept*=".java"]') as HTMLInputElement
    const parameterFile = new File(['account,region\n1001,east\n'], 'accounts.txt', { type: 'text/plain' })
    await act(async () => {
      Object.defineProperty(supplementalInput, 'files', { configurable: true, value: [parameterFile] })
      supplementalInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    await clickImportAction(container, 'Validate Only')
    const validationCalls = apiMock.validateEnterpriseArchiveImport.mock.calls
    expect(validationCalls[validationCalls.length - 1]?.[1]).toEqual(expect.objectContaining({
      supplemental_files: [expect.objectContaining({ name: 'accounts.txt' })],
    }))
  })

  it('lets users attach required files from fidelity blockers and sends them on re-validation', async () => {
    const unresolvedSuperclassBlocker = 'Java runner class Action extends unresolved superclass BasicClient; upload the exact superclass source so construction and lifecycle semantics can be verified before promotion.'
    const blockedJavaDraft = {
      name: 'Blocked Combined Java Vuser',
      version: '1.0.0',
      protocol: 'java_vuser',
      actions: [{ name: 'Java action', type: 'java_vuser_run', params: { method: 'action' } }],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          preserved: {
            fidelity_report: {
              promotion_status: 'blocked',
              blockers: [unresolvedSuperclassBlocker],
            },
          },
        },
      },
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue({
      script: blockedJavaDraft,
      scripts: [blockedJavaDraft],
      detected_protocol: {
        canonical_source_protocol: 'java_vuser',
        apexload_protocol: 'java_vuser',
        display_name: 'LoadRunner Java Vuser',
        import_mode: 'external_runner_required',
        confidence: 'high',
        runner_requirement: 'java_vuser_jvm_runner',
      },
      review_artifact: {
        id: 'java-blocked-review',
        title: 'Blocked combined Java Vuser review',
        status: 'external_runner_required',
        protocol: {
          canonical_source_protocol: 'java_vuser',
          apexload_protocol: 'java_vuser',
          import_mode: 'external_runner_required',
          confidence: 'high',
          runner_requirement: 'java_vuser_jvm_runner',
        },
        summary: 'Resolve the selected lifecycle blocker.',
      },
      fidelity_report: {
        promotion_status: 'blocked',
        blockers: [unresolvedSuperclassBlocker],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        import_mode: 'external_runner_required',
        fidelity_report: {
          promotion_status: 'blocked',
          blockers: [unresolvedSuperclassBlocker],
        },
        migration_readiness: {
          score_pct: 50,
          blocked: false,
          summary: 'Review required',
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
      },
      stats: { total_functions: 1, converted_actions: 1, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
    })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    const zipFile = new File(['zip-content'], 'blocked-java.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [zipFile] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    expect(container.textContent).toContain('Required Files')
    expect(container.textContent).toContain('Required Files To Resolve Fidelity Blockers')
    expect(container.textContent).toContain('BasicClient (BasicClient.java) - missing')

    const supplementalInput = container.querySelector('input[accept*=".java"]') as HTMLInputElement
    const basicClientFile = new File(['public class BasicClient {}'], 'BasicClient.java', { type: 'text/plain' })
    await act(async () => {
      Object.defineProperty(supplementalInput, 'files', { configurable: true, value: [basicClientFile] })
      supplementalInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await flushPromises()

    expect(container.textContent).toContain('BasicClient (BasicClient.java) - attached')
    expect(container.textContent).toContain('Review is stale; re-validate to refresh unresolved required files.')
    expect(container.textContent).not.toContain('No unresolved required files detected in the current review.')

    await clickImportAction(container, 'Validate Only')
    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenLastCalledWith(zipFile, expect.objectContaining({
      supplemental_files: [basicClientFile],
    }))
    expect(container.textContent).toContain('BasicClient (BasicClient.java) - attached')
    expect(container.textContent).not.toContain('Review is stale; re-validate to refresh unresolved required files.')
  })

  it('shows lane-scoped replay preflight and falls back to the response envelope', async () => {
    const lanePreflight = {
      valid: false,
      action_count: 1,
      expected_action_count: 1,
      data_source_count: 0,
      parameter_count: 1,
      missing_variables: ['LANE_PARAMETER'],
      missing_secrets: ['LANE_SECRET'],
      checks: [{ id: 'variables', label: 'Variables', status: 'fail', detail: 'LANE_PARAMETER' }],
    }
    const responsePreflight = {
      valid: false,
      action_count: 1,
      expected_action_count: 1,
      data_source_count: 0,
      parameter_count: 1,
      missing_variables: ['RESPONSE_PARAMETER'],
      missing_secrets: ['RESPONSE_SECRET'],
      checks: [{ id: 'variables', label: 'Variables', status: 'fail', detail: 'RESPONSE_PARAMETER' }],
    }
    const first = {
      name: 'HTTP lane',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: '' },
      actions: [{ name: 'Request', type: 'request', method: 'GET', target: '/' }],
      metadata: { import: { preserved: { replay_preflight: lanePreflight } } },
    }
    const second = {
      name: 'JMS lane',
      version: '1.0.0',
      protocol: 'jms',
      config: { base_url: '' },
      actions: [{ name: 'Publish', type: 'jms_publish', target: 'orders' }],
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
      ...executableEnterpriseResult(first, { preflight: responsePreflight }),
      scripts: [first, second],
      script: first,
    })

    await act(async () => root.render(<EnterpriseArchiveImport />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['multi'], 'multi.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')
    // Missing values are the draft's own dependency findings: the stamped
    // preflight's list is not merged in again beside them.
    expect(container.textContent).not.toContain('Missing value: LANE_PARAMETER')
    const missingSecrets = () => [...container.querySelectorAll('.import-credentials-introduction li')].map(item => item.textContent)
    await clickButton(findButton(container, 'Credentials')!)
    expect(missingSecrets()).toEqual(['LANE_SECRET'])

    await clickButton(container.querySelector<HTMLButtonElement>('[aria-label="Review generated script JMS lane"]')!)
    await clickButton(findButton(container, 'Credentials')!)
    expect(missingSecrets()).toEqual(['RESPONSE_SECRET'])
    expect(container.textContent).not.toContain('Missing value: RESPONSE_PARAMETER')
  })

  it('surfaces TrueClient2 compatibility report from Enterprise Script Archive import responses', async () => {
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      script: {
        name: 'Checkout Web2',
        protocol: 'browser',
        actions: [
          {
            name: 'Custom JS',
            type: 'browser_evaluate_js',
            target: 'window.checkoutReady === true',
            metadata: {
              review_required: true,
              review_gate: 'javascript',
              promotion_blocker: true,
            },
          },
        ],
        metadata: {
          import: {
            source: 'enterprise_script_archive',
            source_script_name: 'CheckoutWeb2.zip',
            preserved: {},
          },
        },
      },
      warnings: ['TruClient 2.0 - Web import is review-only'],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      trueclient2_compat_report: {
        source_script_type: 'TruClient 2.0 - Web',
        source_profile: 'truclient2_web',
        import_mode: 'review_only',
        promotion_status: 'blocked',
        promotion_allowed: false,
        imported_steps: 3,
        converted_actions: 2,
        skipped_review_steps: 1,
        supported_step_families: ['navigate', 'click'],
        review_only_step_families: ['evaluate_javascript'],
        unsupported_step_families: ['if_loop_mapping'],
        selector_confidence_pct: 86,
        selector_candidate_count: 5,
        runtime_parity_status: 'review_required',
        replay_status: 'required',
        javascript_review_gate: 'required',
        frame_window_blockers: 1,
        http_conversion_readiness: 'draft_required',
        fixture_contract_status: { web2_spa_checkout: 'blocked', web2_runtime_parameters: 'supported' },
        findings: ['Review-gated JavaScript is present.'],
        next_actions: ['Run draft browser replay.', 'Approve JavaScript before promotion.'],
      },
      summary: {
        project_file: 'CheckoutWeb2.usr',
        project_sections: ['Actions'],
        runtime_files: ['default.cfg'],
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 3,
        converted_actions: 2,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 1,
      },
    })

    await act(async () => {
      root.render(<EnterpriseArchiveImport />)
    })
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) return

    const file = new File(['zip-content'], 'web2.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) return

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(container.textContent).toContain('TruClient 2 Compatibility')
    expect(container.textContent).toContain('web2 spa checkout: Blocked')
    expect(container.textContent).toContain('web2 runtime parameters: Supported')
    expect(container.textContent).toContain('Blocked')
    expect(container.textContent).toContain('TruClient 2.0 - Web')
    expect(container.textContent).toContain('review_only')
    expect(container.textContent).toContain('2/3')
    expect(container.textContent).toContain('86%')
    expect(container.textContent).toContain('5 candidates')
    expect(container.textContent).toContain('1 frame/window blockers')
    expect(container.textContent).toContain('Review-only steps: evaluate_javascript')
    expect(container.textContent).toContain('Unsupported steps: if_loop_mapping')
    expect(container.textContent).toContain('Review-gated JavaScript is present.')
    expect(container.textContent).toContain('Approve JavaScript before promotion.')
  })

  it('copies selected source mapping snippets', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      value: undefined,
    })
    Object.defineProperty(window.navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })

    await act(async () => {
      root.render(<EnterpriseArchiveImport />)
    })
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) return

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) return

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    await clickButton(findButton(container, 'Source Mapping')!)
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 40)) })
    const copySource = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy mapped source'))
    const copyDsl = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Copy mapped destination'))
    expect(copySource).toBeTruthy()
    expect(copyDsl).toBeTruthy()
    if (!copySource || !copyDsl) return
    expect((copySource as HTMLButtonElement).disabled).toBe(false)
    expect((copyDsl as HTMLButtonElement).disabled).toBe(false)

    await act(async () => {
      copySource.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('web_url'))
    expect(container.textContent).toContain('Copied')

    await act(async () => {
      copyDsl.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('"name": "Homepage"'))
  })

  it('queues multiple enterprise script archives, removes one, and converts the remaining files', async () => {
    const firstFile = new File(['alpha'], 'alpha.zip', { type: 'application/zip' })
    const removedFile = new File(['beta'], 'beta.zip', { type: 'application/zip' })
    const lastFile = new File(['gamma'], 'gamma.zip', { type: 'application/zip' })
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => ({
      script: {
        name: file.name.replace(/\.zip$/i, ''),
        protocol: 'http',
        actions: [{ name: 'Homepage' }],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        project_file: file.name,
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    }))

    await act(async () => {
      root.render(<EnterpriseArchiveImport />)
    })
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }
    expect(fileInput.multiple).toBe(true)

    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [firstFile, removedFile, lastFile],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(container.textContent).toContain('3 archives queued')
    expect(container.textContent).toContain('alpha.zip')
    expect(container.textContent).toContain('beta.zip')
    expect(container.textContent).toContain('gamma.zip')

    const removeBeta = container.querySelector('[aria-label="Remove beta.zip"]') as HTMLButtonElement | null
    expect(removeBeta).toBeTruthy()
    if (!removeBeta) {
      return
    }

    await act(async () => {
      removeBeta.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('2 archives queued')
    expect(container.textContent).not.toContain('beta.zip')

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save reviewed drafts'))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(2)
    expect(apiMock.importEnterpriseArchive.mock.calls[0][0]).toBe(firstFile)
    expect(apiMock.importEnterpriseArchive.mock.calls[1][0]).toBe(lastFile)
    expect(apiMock.importEnterpriseArchive.mock.calls.map(call => (call[0] as File).name)).toEqual(['alpha.zip', 'gamma.zip'])
    expect(container.textContent).toContain('Converted and saved 2 scripts to the library')
    expect(container.textContent).toContain('alpha')
  })

  it('converts every validated archive from the per-item review panel, not just the last-added one', async () => {
    const onImported = vi.fn()
    const firstFile = new File(['alpha'], 'alpha.zip', { type: 'application/zip' })
    const lastFile = new File(['gamma'], 'gamma.zip', { type: 'application/zip' })
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => ({
      script: {
        name: file.name.replace(/\.zip$/i, ''),
        protocol: 'http',
        actions: [{ name: 'Homepage' }],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: { project_file: file.name, unsupported_function_count: 0 },
      stats: { total_functions: 1, converted_actions: 1, extractors: 0, think_times: 0, transactions: 0, skipped: 0 },
    }))

    await act(async () => {
      root.render(<EnterpriseArchiveImport onImported={onImported} />)
    })
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    // Add the archives one at a time so the queue selection lands on the LAST-added item,
    // reproducing the original "only the last script added is imported" report.
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [firstFile] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [lastFile] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(container.textContent).toContain('2 archives queued')

    await clickImportAction(container, 'Validate Only')
    await flushPromises()

    // The per-item review panel renders the last-added (gamma) archive, but its save
    // button now converts every validated archive in the queue.
    const reviewSaveButton = container.querySelector('.script-import-review-actions button:last-child') as HTMLButtonElement | null
    expect(reviewSaveButton).toBeTruthy()
    if (!reviewSaveButton) {
      return
    }
    expect(reviewSaveButton.textContent).toContain('Save reviewed drafts')

    await clickButton(reviewSaveButton)
    await flushPromises()

    // Both archives are converted and saved — not just the last-added (gamma) one.
    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(2)
    expect(apiMock.importEnterpriseArchive.mock.calls.map(call => (call[0] as File).name)).toEqual(['alpha.zip', 'gamma.zip'])
    expect(apiMock.createScript).toHaveBeenCalledTimes(2)
    expect(onImported).toHaveBeenCalledTimes(1)
    expect(onImported.mock.calls[0][0].scripts).toHaveLength(2)
  })

  it('reconciles an ambiguous atomic batch save with the same operation id', async () => {
    const files = [
      new File(['alpha'], 'alpha.zip', { type: 'application/zip' }),
      new File(['gamma'], 'gamma.zip', { type: 'application/zip' }),
    ]
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => executableEnterpriseResult({
      name: file.name.replace(/\.zip$/i, ''),
      version: '1.0.0',
      protocol: 'http',
      actions: [{ name: 'Homepage', type: 'request', method: 'GET', target: '/' }],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          preserved: { server_import_attestation_v1: `attestation-${file.name}` },
        },
      },
    }))
    apiMock.saveEnterpriseArchiveImport
      .mockRejectedValueOnce(new ApiError('response interrupted', 500))
      .mockRejectedValueOnce(new ApiError('receipt still finalizing', 500))
      .mockResolvedValueOnce({
        scripts: files.map((file, index) => ({
          id: `saved-${index}`,
          name: file.name.replace(/\.zip$/i, ''),
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-17T00:00:00Z',
        })),
        count: 2,
      })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: files })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()

    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(2)
    const firstOperationID = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].operation_id
    expect(firstOperationID).toMatch(/^enterprise-archive-/)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[1][0].operation_id).toBe(firstOperationID)
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Choose Convert again to reconcile the same operation')

    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()

    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(3)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[2][0].operation_id).toBe(firstOperationID)
    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(2)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[2][0].scripts)
      .toBe(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts)
    expect(container.textContent).toContain('Converted and saved 2 scripts to the library')
  })

  it('disables the editor for an archive covered by an unconfirmed atomic save until it is reconciled', async () => {
    const onEdit = vi.fn()
    const files = [new File(['alpha'], 'alpha.zip', { type: 'application/zip' })]
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => executableEnterpriseResult({
      name: file.name.replace(/\.zip$/i, ''),
      version: '1.0.0',
      protocol: 'http',
      actions: [{ name: 'Homepage', type: 'request', method: 'GET', target: '/' }],
      metadata: {
        import: {
          source: 'enterprise_script_archive',
          preserved: { server_import_attestation_v1: `attestation-${file.name}` },
        },
      },
    }))
    let interruptFirstSave!: () => void
    apiMock.saveEnterpriseArchiveImport
      .mockImplementationOnce(() => new Promise((_, reject) => { interruptFirstSave = () => reject(new ApiError('response interrupted', 500)) }))
      .mockRejectedValueOnce(new ApiError('receipt still finalizing', 500))
      .mockResolvedValueOnce({
        scripts: files.map((file, index) => ({
          id: `saved-${index}`,
          name: file.name.replace(/\.zip$/i, ''),
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-17T00:00:00Z',
        })),
        count: 1,
      })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: files })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save draft')!)
    await flushPromises()
    // While the save is still in flight, the button says to wait for it;
    // nothing is unconfirmed yet.
    expect(findButton(container, 'Save draft and open in Visual Editor')?.title)
      .toBe('Wait for the current validation, conversion or save to finish before editing.')
    await act(async () => { interruptFirstSave() })
    await flushPromises()
    expect(container.textContent).toContain('Choose Convert again to reconcile the same operation')

    // The save may have landed, so the editor, whose credential-preserving
    // save would convert and save the draft again, waits for the
    // reconciliation.
    const blocked = findButton(container, 'Save draft and open in Visual Editor')
    expect(blocked).toBeTruthy()
    expect(blocked!.disabled).toBe(true)
    expect(blocked!.title).toBe('An earlier save of this archive is unconfirmed. Convert again to reconcile it before editing.')
    await clickButton(blocked!)
    await flushPromises()
    expect(onEdit).not.toHaveBeenCalled()
    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(1)
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)

    // findButton would match the editor button by its "Save draft" prefix.
    const save = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-import-review-actions button'))
      .find(button => button.textContent === 'Save draft')
    expect(save).toBeTruthy()
    await clickButton(save!)
    await flushPromises()
    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(3)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[2][0].operation_id)
      .toBe(apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].operation_id)
    expect(container.textContent).toContain('Converted and saved 1 script to the library')
    expect(container.textContent).not.toContain('An earlier save of this archive is unconfirmed')
  })

  it('reconverts an expired enterprise draft instead of retrying its stale attestation', async () => {
    const files = [
      new File(['alpha'], 'alpha.zip', { type: 'application/zip' }),
      new File(['gamma'], 'gamma.zip', { type: 'application/zip' }),
    ]
    let conversion = 0
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => {
      conversion += 1
      return executableEnterpriseResult({
        name: file.name.replace(/\.zip$/i, ''),
        version: '1.0.0',
        protocol: 'http',
        actions: [{ name: 'Homepage', type: 'request', method: 'GET', target: '/' }],
        metadata: {
          import: {
            source: 'enterprise_script_archive',
            preserved: { server_import_attestation_v1: `attestation-${conversion}` },
          },
        },
      })
    })
    apiMock.saveEnterpriseArchiveImport
      .mockRejectedValueOnce(new ApiError('Conflict', 409, {
        code: 'import_draft_attestation_invalid',
        error: 'enterprise archive import draft is invalid or expired; run the conversion again',
      }))
      .mockResolvedValueOnce({
        scripts: files.map((file, index) => ({
          id: `saved-${index}`,
          name: file.name.replace(/\.zip$/i, ''),
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-17T00:00:00Z',
        })),
        count: 2,
      })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: files })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()

    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(1)
    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(2)
    const expiredOperationID = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].operation_id
    const expiredScripts = apiMock.saveEnterpriseArchiveImport.mock.calls[0][0].scripts
    const expiredAttestations = expiredScripts.map((script: { metadata?: { import?: { preserved?: Record<string, unknown> } } }) => (
      script.metadata?.import?.preserved?.server_import_attestation_v1
    ))
    expect(container.textContent).toContain('The import draft is invalid or expired and could not be saved')

    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()

    expect(apiMock.saveEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(4)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[1][0].operation_id).not.toBe(expiredOperationID)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[1][0].scripts).not.toBe(expiredScripts)
    expect(apiMock.saveEnterpriseArchiveImport.mock.calls[1][0].scripts.map((script: { metadata?: { import?: { preserved?: Record<string, unknown> } } }) => (
      script.metadata?.import?.preserved?.server_import_attestation_v1
    ))).not.toEqual(expiredAttestations)
    expect(container.textContent).toContain('Converted and saved 2 scripts to the library')
  })

  it('keeps a mixed ready-and-review queue mounted while refreshing saved ready scripts', async () => {
    const onImported = vi.fn()
    const readyScript = {
      name: 'Ready Lane',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://ready.example.test' },
      actions: [{ name: 'Ready', type: 'request', method: 'GET', target: '/' }],
    }
    const reviewedScript = {
      name: 'Reviewed Lane',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://review.example.test' },
      actions: [{ name: 'Review', type: 'request', method: 'POST', target: '/review' }],
    }
    // The reviewed lane updates a script changed in APEX since its import, so
    // the batch holds it for review while the ready lane saves.
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => (
      file.name === 'ready.zip'
        ? executableEnterpriseResult(readyScript)
        : executableEnterpriseResult(reviewedScript, {
            existing_scripts: [{
              script_id: 'earlier-reviewed', name: reviewedScript.name, updated_at: '2026-10-15T10:00:00Z',
              matches: 1, same_source: true, edited_since_import: true,
            }],
          })
    ))

    await act(async () => root.render(<EnterpriseArchiveImport onImported={onImported} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [
          new File(['ready'], 'ready.zip', { type: 'application/zip' }),
          new File(['review'], 'review.zip', { type: 'application/zip' }),
        ],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await flushPromises()

    expect(apiMock.createScript).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenNthCalledWith(1, expect.objectContaining({
      scripts: [expect.objectContaining({ name: readyScript.name })],
      stayInImportReview: true,
    }))
    expect(container.textContent).toContain('2 archives queued')
    await clickButton(findButton(container, 'DSL Preview')!)
    expect(container.querySelector('.script-import-review-preview pre')?.textContent).toContain(reviewedScript.name)
    expect(findButton(container, 'Save to script library')).toBeDefined()

    await clickButton(findButton(container, 'Save to script library')!)
    await flushPromises()

    expect(apiMock.createScript).toHaveBeenCalledTimes(2)
    expect(onImported).toHaveBeenCalledTimes(2)
    expect(onImported.mock.calls[1][0]).toEqual(expect.objectContaining({
      scripts: [
        expect.objectContaining({ name: readyScript.name }),
        expect.objectContaining({ name: reviewedScript.name }),
      ],
    }))
    expect(onImported.mock.calls[1][0].stayInImportReview).toBe(true)
  })

  it.each(['none', 'validate', 'policy', 'converted', 'failed-refresh', 'changed-lanes'])('tracks saved lanes without duplicates after %s refresh', async (refresh) => {
    const onImported = vi.fn()
    const first = {
      name: 'Generated Lane A',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://multi.example.test' },
      actions: [{ name: 'A', type: 'request', method: 'GET', target: '/a' }],
    }
    const second = {
      name: 'Generated Lane B',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://multi.example.test' },
      actions: [{ name: 'B', type: 'request', method: 'GET', target: '/b' }],
    }
    // Lane A updates a script changed in APEX since its import, so the batch
    // holds the archive and each lane is saved from its review.
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      ...executableEnterpriseResult(first, {
        existing_scripts: [{
          script_id: 'earlier-lane-a', name: first.name, updated_at: '2026-10-15T10:00:00Z',
          matches: 1, same_source: true, edited_since_import: true,
        }],
      }),
      script: first,
      scripts: [first, second],
    })

    await act(async () => root.render(<EnterpriseArchiveImport onImported={onImported} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['multi'], 'multi.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')
    await clickButton(findButton(container, 'Save to script library')!)
    if (refresh === 'converted') {
      await clickImportAction(container, 'Validate Only')
      expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledTimes(2)
      apiMock.importEnterpriseArchive.mockResolvedValueOnce(await apiMock.importEnterpriseArchive.mock.results[0].value)
      await clickButton(findButton(container, 'Save to script library')!)
    }
    await clickButton(findButton(container, 'Save to script library')!)
    await flushPromises()

    expect(onImported).toHaveBeenNthCalledWith(1, expect.objectContaining({
      scripts: [expect.objectContaining({ name: first.name })],
      stayInImportReview: true,
    }))
    await clickButton(findButton(container, 'DSL Preview')!)
    expect(container.querySelector('.script-import-review-preview pre')?.textContent).toContain(second.name)
    expect(container.textContent).toContain('Generated Lane A')
    expect(container.textContent).toContain('Saved')

    if (refresh !== 'none' && refresh !== 'converted') {
      if (refresh === 'failed-refresh' || refresh === 'changed-lanes') {
        if (refresh === 'failed-refresh') apiMock.importEnterpriseArchive.mockRejectedValueOnce(new Error('Refresh temporarily unavailable'))
        else apiMock.importEnterpriseArchive.mockResolvedValueOnce(executableEnterpriseResult(first))
        await clickImportAction(container, 'Validate Only')
        expect(container.textContent).toContain(refresh === 'failed-refresh' ? 'Refresh temporarily unavailable' : 'The generated script lanes changed')
        expect(apiMock.createScript).toHaveBeenCalledTimes(1)
      }
      apiMock.importEnterpriseArchive.mockResolvedValueOnce(executableEnterpriseResult(first, { scripts: [first, second] }))
      if (refresh === 'policy') {
        await act(async () => container.querySelector<HTMLInputElement>('.lr-advanced-policy input')!.click())
      }
      await clickImportAction(container, 'Validate Only')
      await flushPromises()
      expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(refresh === 'failed-refresh' || refresh === 'changed-lanes' ? 3 : 2)
      expect(apiMock.createScript).toHaveBeenCalledTimes(1)
      expect(container.textContent).toContain('Generated Lane A')
    }

    await clickButton(findButton(container, 'Save to script library')!)
    await flushPromises()

    expect(apiMock.createScript).toHaveBeenCalledTimes(2)
    expect(onImported.mock.calls[1][0].scripts).toEqual([
      expect.objectContaining({ name: first.name }),
      expect.objectContaining({ name: second.name }),
    ])
    expect(onImported.mock.calls[1][0].stayInImportReview).toBe(true)
  })

  it('discards a protected source session when its nonselected queue item is removed', async () => {
    const firstFile = new File(['alpha'], 'alpha.zip', { type: 'application/zip' })
    const secondFile = new File(['beta'], 'beta.zip', { type: 'application/zip' })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => (
      executableEnterpriseResult({
        name: file.name,
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: '' },
        actions: [{ name: 'Request', type: 'request', method: 'GET', target: '/' }],
      }, {
        source_secret_session_id: `${file.name}-source-session`,
        source_secret_session_expires_at: '2099-01-01T00:00:00Z',
      })
    ))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [firstFile, secondFile],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')

    expect(container.querySelector('.lr-file-row.active')?.textContent).toContain(firstFile.name)
    await clickButton(container.querySelector<HTMLButtonElement>('[aria-label="Remove beta.zip"]')!)
    await flushPromises()

    expect(apiMock.discardImportSecretSession).toHaveBeenCalledTimes(1)
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'beta.zip-source-session',
    })
    expect(container.textContent).toContain(firstFile.name)
    expect(container.textContent).not.toContain(secondFile.name)
  })

  it('discards only the selected archive source session when opening its draft in the editor', async () => {
    const onEdit = vi.fn()
    const resultFor = (file: File) => executableEnterpriseResult({
      name: file.name,
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: '' },
      actions: [{ name: 'Request', type: 'request', method: 'GET', target: '/' }],
    }, {
      source_secret_session_id: `${file.name}-source-session`,
      source_secret_session_expires_at: '2099-01-01T00:00:00Z',
    })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => resultFor(file))
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => resultFor(file))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [
          new File(['alpha'], 'alpha.zip', { type: 'application/zip' }),
          new File(['beta'], 'beta.zip', { type: 'application/zip' }),
        ],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await flushPromises()
    apiMock.discardImportSecretSession.mockClear()

    await clickButton(findButton(container, 'Open draft in Visual Editor')!)
    await flushPromises()

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ name: 'alpha.zip' }), undefined, expect.any(Function), expect.any(Function))
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledTimes(1)
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'alpha.zip-source-session',
    })
  })

  it('converts a validated archive again when the editor saved one of its drafts, keeping that one', async () => {
    const onEdit = vi.fn()
    const onImported = vi.fn()
    const lane = (name: string) => ({
      name, version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: `${name} request`, type: 'request', method: 'GET', target: '/' }],
    })
    const twoDrafts = { ...executableEnterpriseResult(lane('First Lane')), scripts: [lane('First Lane'), lane('Second Lane')] }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(twoDrafts)
    apiMock.importEnterpriseArchive.mockResolvedValue(twoDrafts)

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} onImported={onImported} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['lanes'], 'lanes.zip', { type: 'application/zip' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await flushPromises()
    await clickButton(findButton(container, 'Open draft in Visual Editor')!)
    await flushPromises()
    const recordSave = onEdit.mock.calls[0]?.[2] as ((saved: { id: string; name: string }) => void) | undefined
    expect(recordSave).toBeTruthy()

    apiMock.importEnterpriseArchive.mockClear()
    let finishConversion!: () => void
    apiMock.importEnterpriseArchive.mockImplementationOnce(() => new Promise(resolve => { finishConversion = () => resolve(twoDrafts) }))
    const saved = { id: 'script-first-lane', name: 'First Lane', protocol: 'http', version: '1.0.0', created_at: '2026-10-09T00:00:00Z' }
    await act(async () => { recordSave!(saved) })
    await flushPromises()
    // While the remaining draft is converted again, the page says so and the
    // options stay put.
    expect(container.textContent).toContain('Converting the remaining drafts of lanes.zip again')
    const baseURL = container.querySelector<HTMLInputElement>('input[placeholder="Auto-detected from first URL"]')
    expect(baseURL?.disabled).toBe(true)
    await act(async () => { finishConversion() })
    await flushPromises()
    await flushPromises()
    expect(baseURL?.disabled).toBe(false)
    expect(container.textContent).not.toContain('Converting the remaining drafts of lanes.zip again')
    // The remaining draft was converted again; the saved one is kept.
    expect(apiMock.importEnterpriseArchive.mock.calls.map(call => (call[0] as File).name)).toEqual(['lanes.zip'])
    expect(onImported).toHaveBeenCalledWith({ scripts: [saved], stayInImportReview: true })
    expect(container.textContent).toContain('Saved First Lane to the script library')
  })

  it('keeps the options and the editor waiting while an archive\'s remaining drafts are converted again', async () => {
    const onEdit = vi.fn()
    const onImported = vi.fn()
    const lane = (name: string) => ({
      name, version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: `${name} request`, type: 'request', method: 'GET', target: '/' }],
    })
    const twoDrafts = { ...executableEnterpriseResult(lane('First Lane')), scripts: [lane('First Lane'), lane('Second Lane')] }
    const readiness = {
      score_pct: 72,
      blocked: true,
      summary: 'Migration readiness score 72%. Blocking runtime settings matched the selected block statuses: partial.',
      blocking_statuses: ['partial'],
      blocking_settings: [{ id: 'logging', area: 'Logging', concept: 'Log level', status: 'partial', runtime_files: ['default.cfg'] }],
      policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
    }
    const blocked = executableEnterpriseResult({
      name: 'Blocked Runtime Script', version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: 'Homepage', type: 'request', method: 'GET', target: '/' }],
      metadata: { import: { source: 'enterprise_script_archive', preserved: { runtime_settings_migration_readiness: readiness } } },
    })
    const blockedResult = {
      ...blocked,
      summary: { ...blocked.summary, migration_readiness: readiness },
      review_sections: [{ key: 'runtime_settings_migration_readiness', title: 'Migration Readiness', severity: 'warning', summary: 'Runtime settings block promotion under the active policy.', items: ['Logging'] }],
    }
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => file.name === 'blocked.zip' ? blockedResult : twoDrafts)
    apiMock.importEnterpriseArchive.mockResolvedValue(twoDrafts)

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} onImported={onImported} />))
    await flushPromises()
    await act(async () => {
      container.querySelectorAll<HTMLInputElement>('.lr-advanced-policy input')[0].click()
      container.querySelectorAll<HTMLInputElement>('.lr-advanced-policy input')[1].click()
    })
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['lanes'], 'lanes.zip', { type: 'application/zip' }), new File(['blocked'], 'blocked.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await flushPromises()
    await clickButton(findButton(container, 'Open draft in Visual Editor')!)
    await flushPromises()
    const recordSave = onEdit.mock.calls[0]?.[2] as ((saved: { id: string; name: string }) => void) | undefined
    expect(recordSave).toBeTruthy()
    apiMock.importEnterpriseArchive.mockClear()
    let finishConversion!: () => void
    apiMock.importEnterpriseArchive.mockImplementationOnce(() => new Promise(resolve => { finishConversion = () => resolve(twoDrafts) }))
    await act(async () => { recordSave!({ id: 'script-first-lane', name: 'First Lane', protocol: 'http', version: '1.0.0', created_at: '2026-10-09T00:00:00Z' } as never) })
    await flushPromises()
    expect(container.textContent).toContain('Converting the remaining drafts of lanes.zip again')

    // The other archive's editor waits, and says for what. Its review offers
    // to relax its policy, which would change the locked options: that waits
    // too.
    const blockedItem = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.startsWith('blocked.zip'))
    expect(blockedItem).toBeTruthy()
    await clickButton(blockedItem!)
    expect(findButton(container, 'Open draft in Visual Editor')?.title).toBe('Wait for the remaining drafts to be converted again before editing.')
    const relax = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Allow partial runtime settings and refresh review')
    expect(relax).toBeTruthy()
    expect(relax!.disabled).toBe(true)
    expect(relax!.title).toBe('Wait for the current archive operation to finish before changing the options.')
    apiMock.validateEnterpriseArchiveImport.mockClear()
    await clickButton(relax!)
    expect(apiMock.validateEnterpriseArchiveImport).not.toHaveBeenCalled()

    await act(async () => { finishConversion() })
    await flushPromises()
    await flushPromises()
    expect(container.textContent).not.toContain('Converting the remaining drafts of lanes.zip again')
    const relaxAfter = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Allow partial runtime settings and refresh review')
    expect(relaxAfter).toBeTruthy()
    expect(relaxAfter!.disabled).toBe(false)
    expect(relaxAfter!.title).toBe('')
  })

  it('asks to finish an open settings edit before relaxing the policy', async () => {
    const readiness = {
      score_pct: 72,
      blocked: true,
      summary: 'Migration readiness score 72%. Blocking runtime settings matched the selected block statuses: partial.',
      blocking_statuses: ['partial'],
      blocking_settings: [{ id: 'logging', area: 'Logging', concept: 'Log level', status: 'partial', runtime_files: ['default.cfg'] }],
      policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
    }
    const blocked = executableEnterpriseResult({
      name: 'Blocked Runtime Script', version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: 'Homepage', type: 'request', method: 'GET', target: '/' }],
      metadata: { import: { source: 'enterprise_script_archive', preserved: { runtime_settings_migration_readiness: readiness } } },
    })
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue({
      ...blocked,
      summary: { ...blocked.summary, migration_readiness: readiness },
      review_sections: [{ key: 'runtime_settings_migration_readiness', title: 'Migration Readiness', severity: 'warning', summary: 'Runtime settings block promotion under the active policy.', items: ['Logging'] }],
    })

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={vi.fn()} />))
    await flushPromises()
    await act(async () => {
      container.querySelectorAll<HTMLInputElement>('.lr-advanced-policy input')[0].click()
      container.querySelectorAll<HTMLInputElement>('.lr-advanced-policy input')[1].click()
    })
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['blocked'], 'blocked.zip', { type: 'application/zip' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await flushPromises()
    const relax = () => Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Allow partial runtime settings and refresh review')
    expect(relax()?.disabled).toBe(false)

    const showUnconfigured = Array.from(container.querySelectorAll<HTMLLabelElement>('label'))
      .find(label => label.textContent?.includes('unconfigured APEX settings'))?.querySelector('input')
    expect(showUnconfigured).toBeTruthy()
    await act(async () => showUnconfigured!.click())
    // The runtime table's edit action for the canonical group it opened on.
    const editHTTP = Array.from(container.querySelectorAll<HTMLButtonElement>('.import-category-editbar button')).find(button => button.textContent?.startsWith('Edit '))
    expect(editHTTP).toBeTruthy()
    await clickButton(editHTTP!)
    // Nothing is running; the open edit is what holds the options.
    expect(relax()).toBeTruthy()
    expect(relax()!.disabled).toBe(true)
    expect(relax()!.title).toBe('Apply or cancel the open setting or credential edits before changing the options.')
  })

  it('does not call a later conversion of the same archive a re-conversion once the project changed', async () => {
    const onEdit = vi.fn()
    const onImported = vi.fn()
    const lane = (name: string) => ({
      name, version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: `${name} request`, type: 'request', method: 'GET', target: '/' }],
    })
    const twoDrafts = { ...executableEnterpriseResult(lane('First Lane')), scripts: [lane('First Lane'), lane('Second Lane')] }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(twoDrafts)
    apiMock.importEnterpriseArchive.mockResolvedValue(twoDrafts)

    const render = (projectId: string) => root.render(<EnterpriseArchiveImport projectId={projectId} onEdit={onEdit} onImported={onImported} />)
    await act(async () => render('project-1'))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['lanes'], 'lanes.zip', { type: 'application/zip' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    await flushPromises()
    await clickButton(findButton(container, 'Open draft in Visual Editor')!)
    await flushPromises()
    const recordSave = onEdit.mock.calls[0]?.[2] as ((saved: { id: string; name: string }) => void) | undefined
    expect(recordSave).toBeTruthy()
    apiMock.importEnterpriseArchive.mockImplementationOnce(() => new Promise(() => {}))
    await act(async () => { recordSave!({ id: 'script-first-lane', name: 'First Lane', protocol: 'http', version: '1.0.0', created_at: '2026-10-09T00:00:00Z' } as never) })
    await flushPromises()
    expect(container.textContent).toContain('Converting the remaining drafts of lanes.zip again')

    // The project changes while that request is still out; the archive is
    // validated and converted again there.
    await act(async () => render('project-2'))
    await flushPromises()
    expect(container.textContent).not.toContain('Converting the remaining drafts of lanes.zip again')
    await clickImportAction(container, 'Validate Only')
    await flushPromises()
    let finishConversion!: () => void
    apiMock.importEnterpriseArchive.mockImplementationOnce(() => new Promise(resolve => { finishConversion = () => resolve(twoDrafts) }))
    await clickButton(findButton(container, 'Save draft')!)
    await flushPromises()
    expect(finishConversion).toBeTruthy()
    expect(container.textContent).not.toContain('Converting the remaining drafts of lanes.zip again')
    expect(container.textContent).not.toContain('Converting remaining drafts…')
    await act(async () => { finishConversion() })
    await flushPromises()
  })

  it('disables the editor while a validate batch is still running', async () => {
    const onEdit = vi.fn()
    const resultFor = (file: File) => executableEnterpriseResult({
      name: file.name, version: '1.0.0', protocol: 'http', config: { base_url: '' },
      actions: [{ name: 'Request', type: 'request', method: 'GET', target: '/' }],
    })
    let finishSecond!: () => void
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => file.name === 'beta.zip'
      ? new Promise(resolve => { finishSecond = () => resolve(resultFor(file)) })
      : resultFor(file))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['alpha'], 'alpha.zip', { type: 'application/zip' }), new File(['beta'], 'beta.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await flushPromises()
    // alpha's review is shown while beta is still validating. Its editor
    // button stays, disabled, and says why.
    expect(container.textContent).toContain('alpha.zip')
    const whileValidating = findButton(container, 'Open draft in Visual Editor')
    expect(whileValidating).toBeTruthy()
    expect(whileValidating!.disabled).toBe(true)
    expect(whileValidating!.title).toBe('Wait for the current validation, conversion or save to finish before editing.')
    await act(async () => { finishSecond() })
    await flushPromises()
    const afterValidating = findButton(container, 'Open draft in Visual Editor')
    expect(afterValidating).toBeTruthy()
    expect(afterValidating!.disabled).toBe(false)
    await clickButton(afterValidating!)
    await flushPromises()
    expect(onEdit).toHaveBeenCalledTimes(1)
  })

  it('says why the section editor buttons are disabled while a validate batch runs', async () => {
    const onEdit = vi.fn()
    // The default validation result has review sections with editor buttons.
    const reviewResult = await apiMock.validateEnterpriseArchiveImport(new File(['default'], 'default.zip'))
    let finishSecond!: () => void
    apiMock.validateEnterpriseArchiveImport.mockReset()
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => file.name === 'beta.zip'
      ? new Promise(resolve => { finishSecond = () => resolve(reviewResult) })
      : reviewResult)

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [new File(['alpha'], 'alpha.zip', { type: 'application/zip' }), new File(['beta'], 'beta.zip', { type: 'application/zip' })],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await flushPromises()
    const sectionButtons = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.replay-panel-actions button'))
      .filter(button => button.textContent === 'Open Imported Script In Editor')
    expect(sectionButtons().length).toBeGreaterThan(0)
    for (const button of sectionButtons()) {
      expect(button.disabled).toBe(true)
      expect(button.title).toBe('Wait for the current validation, conversion or save to finish before editing.')
    }
    await act(async () => { finishSecond() })
    await flushPromises()
    expect(sectionButtons().length).toBeGreaterThan(0)
    for (const button of sectionButtons()) {
      expect(button.disabled).toBe(false)
      expect(button.title).toBe('')
    }
  })

  it.each(['accepted', 'no-project', 'protocol-gate', 'project', 'folder', 'options', 'generation'] as const)('records only the current editor approval outcome: %s', async change => {
    const projectId = change === 'no-project' ? undefined : 'project-1'
    const expectedAccepted = change === 'accepted' || change === 'no-project' || change === 'protocol-gate'
    const onEdit = vi.fn()
    const onImported = vi.fn()
    const lane = (name: string) => ({ name, version: '1.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'Request', type: 'request', method: 'GET', target: '/' }] })
    const first = lane('First Lane')
    const twoDrafts = { ...executableEnterpriseResult(first, change === 'protocol-gate' ? {
      detected_protocol: { canonical_source_protocol: 'sap_gui', apexload_protocol: 'sap_gui', import_mode: 'external_runner_required', confidence: 'high' },
      review_artifact: { id: 'source-review', title: 'Source review', status: 'external_runner_required', summary: 'Retained source evidence' },
    } : {}), scripts: [first, lane('Sibling Lane')], source_secret_session_id: 'shared-source-session' }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValue(twoDrafts)
    apiMock.importEnterpriseArchive.mockResolvedValue(twoDrafts)
    await act(async () => root.render(<EnterpriseArchiveImport projectId={projectId} folderId="folder-1" onEdit={onEdit} onImported={onImported} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['lanes'], 'lanes.zip', { type: 'application/zip' }), new File(['other'], 'other.zip', { type: 'application/zip' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await flushPromises()
    apiMock.discardImportSecretSession.mockClear()
    await clickButton(findButton(container, 'Open draft in Visual Editor')!)
    await flushPromises()
    const queued = onEdit.mock.calls[0]?.[3] as (receipt: { sessionId: string; name: string; projectId: string; folderId: string }) => boolean
    expect(queued).toBeTypeOf('function')
    // The protected source belongs to both lanes, including the unsaved sibling.
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled()
    if (change === 'project' || change === 'folder') {
      await act(async () => root.render(<EnterpriseArchiveImport projectId={change === 'project' ? 'project-2' : 'project-1'} folderId={change === 'folder' ? 'folder-2' : 'folder-1'} onEdit={onEdit} onImported={onImported} />))
    } else if (change === 'options') {
      const baseURL = container.querySelector<HTMLInputElement>('input[placeholder="Auto-detected from first URL"]')!
      await act(async () => { Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!.call(baseURL, 'https://changed.example'); baseURL.dispatchEvent(new Event('input', { bubbles: true })) })
    } else if (change === 'generation') {
      await clickImportAction(container, 'Validate 2 Scripts')
      await flushPromises()
    }
    let accepted = false
    await act(async () => { accepted = queued({ sessionId: 'approval-session', name: 'Edited Java Lane', projectId: projectId || '', folderId: 'folder-1' }) })
    await flushPromises()
    expect(accepted).toBe(expectedAccepted)
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(onImported).not.toHaveBeenCalled()
    if (!expectedAccepted) {
      expect(container.textContent).not.toContain('Queued Edited Java Lane for approval')
    } else {
      expect(container.textContent).toContain('Queued Edited Java Lane for approval (session approval-session)')
      expect(container.textContent).toContain('Queued for approval')
      expect(container.textContent).toContain('1 approval session queued')
      expect(container.textContent).toContain('Sibling Lane')
      expect(container.textContent).not.toContain('Saved First Lane to the script library')
      const save = findButton(container, 'Queued for approval')!
      expect(save.disabled).toBe(true)
      // Refreshing a partly handled archive retains its queue receipt and sibling.
      await clickImportAction(container, 'Validate 2 Scripts')
      await flushPromises()
      expect(container.textContent).toContain('Queued for approval')
      expect(container.textContent).toContain('Sibling Lane')
    }
  })

  it('records a draft the script editor saved, as its own save does, and moves on', async () => {
    const onEdit = vi.fn()
    const onImported = vi.fn()
    const resultFor = (file: File) => executableEnterpriseResult({
      name: file.name,
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: '' },
      actions: [{ name: 'Request', type: 'request', method: 'GET', target: '/' }],
    })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => resultFor(file))
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => resultFor(file))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" onEdit={onEdit} onImported={onImported} />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [
          new File(['alpha'], 'alpha.zip', { type: 'application/zip' }),
          new File(['beta'], 'beta.zip', { type: 'application/zip' }),
        ],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await flushPromises()
    await clickButton(findButton(container, 'Open draft in Visual Editor')!)
    await flushPromises()
    const recordSave = onEdit.mock.calls[0]?.[2] as ((saved: { id: string; name: string }) => void) | undefined
    expect(recordSave).toBeTruthy()

    const saved = { id: 'script-alpha', name: 'alpha.zip', protocol: 'http', version: '1.0.0', created_at: '2026-10-09T00:00:00Z' }
    await act(async () => { recordSave!(saved) })
    await flushPromises()
    expect(onImported).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenCalledWith({ scripts: [saved], stayInImportReview: true })
    expect(container.textContent).toContain('Saved alpha.zip to the script library. Continue reviewing the remaining generated scripts')
    // A second report of the same save changes nothing.
    await act(async () => { recordSave!(saved) })
    expect(onImported).toHaveBeenCalledTimes(1)
    // The review's own save converts and saves only what is left: beta.
    apiMock.importEnterpriseArchive.mockClear()
    const saveReviewed = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save reviewed drafts'))
    expect(saveReviewed).toBeTruthy()
    await act(async () => { saveReviewed!.click() })
    await flushPromises()
    await flushPromises()
    expect(apiMock.importEnterpriseArchive.mock.calls.map(call => (call[0] as File).name)).toEqual(['beta.zip'])
  })

  it('announces import progress and failed queue item details', async () => {
    const firstFile = new File(['alpha'], 'alpha.zip', { type: 'application/zip' })
    const failedFile = new File(['gamma'], 'gamma.zip', { type: 'application/zip' })
    let resolveFirstImport: ((value: unknown) => void) | null = null
    let rejectSecondImport: ((error: unknown) => void) | null = null

    apiMock.importEnterpriseArchive
      .mockImplementationOnce(() => new Promise(resolve => {
        resolveFirstImport = resolve
      }))
      .mockImplementationOnce(() => new Promise((_resolve, reject) => {
        rejectSecondImport = reject
      }))

    await act(async () => {
      root.render(<EnterpriseArchiveImport />)
    })
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [firstFile, failedFile],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save reviewed drafts'))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('.lr-import-progress')?.textContent).toContain('Processing 2 reviewed archives')
    const convertingRows = Array.from(container.querySelectorAll('.lr-file-row.converting'))
    expect(convertingRows).toHaveLength(2)

    await act(async () => {
      resolveFirstImport?.({
        script: {
          name: 'alpha',
          protocol: 'http',
          actions: [{ name: 'Homepage' }],
        },
        warnings: [],
        unsupported_elements: [],
        assumptions: [],
        review_sections: [],
        repair_suggestions: [],
        summary: {
          project_file: 'alpha.zip',
          unsupported_function_count: 0,
        },
        stats: {
          total_functions: 1,
          converted_actions: 1,
          extractors: 0,
          think_times: 0,
          transactions: 0,
          skipped: 0,
        },
      })
    })
    await flushPromises()

    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(2)

    await act(async () => {
      rejectSecondImport?.(new Error('Unsupported archive layout'))
    })
    await flushPromises()

    expect(container.querySelector('.script-import-review-save-disabled-reason')?.textContent).toContain('must pass validation')
    expect(container.textContent).toContain('Converted and saved 1 script to the library; 1 archive failed')
    expect(container.textContent).toContain('1 enterprise script archive failed during import review')
    expect(container.textContent).toContain('Unsupported archive layout')

    const failedRow = Array.from(container.querySelectorAll('.lr-file-row')).find(row => row.textContent?.includes('gamma.zip'))
    expect(failedRow?.className).toContain('failed')
  })

  it('shows gated draft review and saves a review artifact for external-runner imports', async () => {
    const sapSourceReview = {
      source_files: [
        {
          path: 'Action.c',
          language: 'c',
          content: 'Action()\n{\n  sapgui_set_text("wnd[0]/usr/txtRSYST-BNAME", "APEXUSER", LAST);\n}',
        },
      ],
      mappings: [
        {
          id: 'sapgui-set-user',
          source_file: 'Action.c',
          start_line: 3,
          end_line: 3,
          function: 'sapgui_set_text',
          target_path: 'actions[1]',
          target_name: 'Set User',
          target_kind: 'action',
          status: 'review_only',
          support_mode: 'external_required',
          notes: 'Requires the SAP GUI external runner bridge.',
        },
      ],
    }
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      scripts: [
        {
          name: 'SAP GUI Draft',
          version: '1.0.0',
          protocol: 'sap_gui',
          config: {
            base_url: '',
            sapgui: {
              connection_string: 'ASHOST=sap.example.test SYSNR=00',
              client: '100',
              username: 'APEXUSER',
              password: 'imported-sap-password',
              session_behavior: 'reuse',
            },
          },
          actions: [
            {
              name: 'Connect',
              type: 'sapgui_connect',
              target: 'ASHOST=sap.example.test SYSNR=00',
            },
            {
              name: 'Set User',
              type: 'sapgui_set',
              target: 'wnd[0]/usr/txtRSYST-BNAME',
              value: 'APEXUSER',
            },
          ],
          metadata: {
            import: {
              source: 'enterprise_script_archive',
              source_script_name: 'SAPGUI.usr',
              preserved: {
                source_review: sapSourceReview,
              },
            },
          },
        },
      ],
      script: {
        name: 'SAP GUI Draft',
        version: '1.0.0',
        protocol: 'sap_gui',
        config: {
          base_url: '',
          sapgui: {
            connection_string: 'ASHOST=sap.example.test SYSNR=00',
            client: '100',
            username: 'APEXUSER',
            password: 'imported-sap-password',
            session_behavior: 'reuse',
          },
        },
        actions: [
          {
            name: 'Connect',
            type: 'sapgui_connect',
            target: 'ASHOST=sap.example.test SYSNR=00',
          },
          {
            name: 'Set User',
            type: 'sapgui_set',
            target: 'wnd[0]/usr/txtRSYST-BNAME',
            value: 'APEXUSER',
          },
        ],
        metadata: {
          import: {
            source: 'enterprise_script_archive',
            source_script_name: 'SAPGUI.usr',
            preserved: {
              source_review: sapSourceReview,
            },
          },
        },
      },
      detected_protocol: {
        canonical_source_protocol: 'sap_gui',
        display_name: 'SAP GUI',
        import_mode: 'external_runner_required',
        confidence: 'high',
        bundle: 'Foundation Entitlement',
        runner_requirement: 'windows_sap_gui_runner',
        required_evidence: ['External runner bridge approval'],
        signals: ['.usr [General] Type=SAP GUI'],
      },
      review_artifact: {
        id: 'lr-review-sap',
        title: 'SAP GUI review artifact',
        status: 'external_runner_required',
        protocol: {
          canonical_source_protocol: 'sap_gui',
          display_name: 'SAP GUI',
          import_mode: 'external_runner_required',
          confidence: 'high',
          runner_requirement: 'windows_sap_gui_runner',
        },
        summary: 'SAP GUI requires an external SAP GUI runner bridge.',
        required_evidence: ['External runner bridge approval'],
        next_actions: ['Attach external runner approval.'],
      },
      warnings: ['Import was classified as external_runner_required; generated draft requires an approved external runner.'],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [
        {
          key: 'review_artifact',
          title: 'Protocol Review Artifact',
          severity: 'warning',
          summary: 'SAP GUI requires an external SAP GUI runner bridge.',
          items: ['Required evidence: External runner bridge approval'],
        },
      ],
      repair_suggestions: [],
      secret_binding_requirements: [{
        id: 'sapgui-password',
        path: '/config/sapgui/password',
        label: 'SAP GUI password',
        context: 'External-runner credential',
        suggested_name: 'SAPGUI_PASSWORD',
        script_index: 0,
        script_name: 'SAP GUI Draft',
        destination_value_preserved: true,
      }],
      summary: {
        import_mode: 'external_runner_required',
        source_review: sapSourceReview,
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 2,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })

    await act(async () => {
      root.render(<EnterpriseArchiveImport projectId="project-1" />)
    })
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }
    const file = new File(['zip-content'], 'sap.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }
    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    await flushPromises()

    expect(container.textContent).toContain('Review')
    expect(container.textContent).toContain('SAP GUI')
    expect(container.textContent).toContain('External Runner Required')
    expect(container.textContent).toContain('external_runner_required')
    expect(container.textContent).toContain('Runner: windows_sap_gui_runner')
    expect(container.textContent).toContain('SAP GUI review artifact')
    await clickButton(findButton(container, 'DSL Preview')!)
    expect(container.textContent).toContain('sapgui_set')
    await clickButton(findButton(container, 'Review')!)
    await clickButton(findButton(container, 'Source Mapping')!)
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 40)) })
    expect(container.textContent).toContain('external required')
    expect(Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))).toBeUndefined()

    const saveArtifactButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Save review artifact'))
    expect(saveArtifactButton).toBeTruthy()
    if (!saveArtifactButton) {
      return
    }
    await act(async () => {
      saveArtifactButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.createAuthoringSession).toHaveBeenCalledWith(expect.objectContaining({
      project_id: 'project-1',
      source: 'source_review_artifact',
      review_state: expect.objectContaining({
        review_artifact: expect.objectContaining({ id: 'lr-review-sap' }),
      }),
      draft: expect.objectContaining({
        protocol: 'sap_gui',
        config: expect.objectContaining({
          sapgui: expect.objectContaining({ password: 'imported-sap-password' }),
        }),
        actions: expect.arrayContaining([
          expect.objectContaining({ type: 'sapgui_set' }),
        ]),
      }),
    }))
    expect(apiMock.createScript).not.toHaveBeenCalled()
  })


  it('runs validate-only review with preserve transaction option', async () => {
    await act(async () => {
      root.render(<EnterpriseArchiveImport />)
    })

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const checkboxes = [
      'Add default status_code assertions', 'Preserve transaction names in generated actions',
      'Use Salesforce-aware HTTP draft', 'Treat partial runtime settings as blockers',
      'Treat preserved-only runtime settings as blockers', 'Treat non-applicable runtime settings as blockers',
    ].map(text => Array.from(container.querySelectorAll('label')).find(label => label.textContent?.trim() === text)?.querySelector('input') as HTMLInputElement)
    expect(checkboxes).toHaveLength(6)
    await act(async () => {
      checkboxes[1].dispatchEvent(new MouseEvent('click', { bubbles: true }))
      checkboxes[3].dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Script'))
    expect(validateButton).toBeTruthy()
    expect(container.querySelector('[aria-label="enterprise protocol import coverage"]')).toBeNull()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledWith(file, {
      name: undefined,
      project_id: undefined,
      base_url: undefined,
      include_assertions: true,
      preserve_transactions: false,
      migration_block_statuses: ['blocked', 'partial'],
    })
    expect(container.textContent).toContain('Review and resolve')
    expect(container.querySelector('.script-import-review-original-diagnostics')).toBeNull()
    expect(container.querySelector('.lr-issue-queue')?.textContent).toContain('validation review')
    expect(container.textContent).toContain('Unsupported source functions (1)')
    expect(container.querySelector('[aria-label="enterprise protocol import coverage"]')).toBeNull()

    const reviewTabs = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tablist"][aria-label="Script archive review sections"] [role="tab"]'))
    // Tab names may carry the unresolved count; compare the section labels.
    expect(reviewTabs.map(tab => (tab.getAttribute('aria-label') || tab.textContent || '').replace(/, \d+ unresolved grouped issues?$/, ''))).toEqual([
      'Review',
      'Credentials',
      'Data & parameters',
      'Runtime settings',
      'DSL Preview',
      'Source Mapping',
    ])
    expect(reviewTabs[0]?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector<HTMLElement>('.lr-validation-review-overview')?.hidden).toBe(false)
    expect(container.querySelector<HTMLElement>('.lr-validation-review-preserved')?.hidden).toBe(true)
    expect(container.querySelector('.script-import-review-preview')).toBeNull()
    expect(container.querySelector('.script-import-review-preview-aside')).toBeNull()

    // The Runtime settings coverage button shares the prefix; click the tab itself.
    await clickButton(reviewTabs.find(tab => tab.getAttribute('aria-label') === 'Runtime settings')!)
    expect(reviewTabs.find(tab => tab.getAttribute('aria-label') === 'Runtime settings')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector<HTMLElement>('.lr-validation-review-overview')?.hidden).toBe(true)
    expect(container.querySelector<HTMLElement>('.lr-validation-review-preserved')?.hidden).toBe(false)
    expect(container.textContent).toContain('Runtime settings')

    await clickButton(findButton(container, 'DSL Preview')!)
    expect(reviewTabs.find(tab => tab.textContent === 'DSL Preview')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.script-import-review-preview summary h4')?.textContent).toBe('DSL Preview — read-only')
    expect(container.querySelector('.script-import-review-preview-aside')).toBeNull()

    await clickButton(findButton(container, 'Source Mapping')!)
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 40)) })
    expect(reviewTabs.find(tab => tab.textContent === 'Source Mapping')?.getAttribute('aria-selected')).toBe('true')
    expect(container.querySelector('.script-import-review-preview')).toBeNull()
    expect(container.querySelector('.script-import-review-preview-aside .source-map-review')).not.toBeNull()
  })

  it('opens the nested Salesforce native preview candidate draft directly in the editor with unredacted values', async () => {
    const onEdit = vi.fn()
    const nativeScript = {
      name: 'Demo Salesforce Native Preview',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://acme.my.salesforce.com' },
      actions: [
        {
          name: 'Salesforce Login',
          type: 'request',
          method: 'POST',
          target: '/login',
          body: 'password=literal-sf-pass',
        },
        {
          name: 'Open Account',
          type: 'request',
          method: 'POST',
          target: '/aura',
        },
      ],
    }
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
      script: {
        name: 'Demo Enterprise Script Archive',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://acme.my.salesforce.com' },
        actions: [
          {
            name: 'Homepage',
            type: 'request',
            method: 'GET',
            target: '/',
          },
          {
            name: 'Aura Action',
            type: 'request',
            method: 'POST',
            target: '/aura',
          },
        ],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [
        {
          key: 'salesforce_review',
          title: 'Salesforce Review',
          severity: 'info',
          summary: 'Detected Salesforce domains with HAR coverage.',
          items: ['Domain: acme.my.salesforce.com'],
        },
      ],
      repair_suggestions: [],
      summary: {
        project_file: 'Demo.usr',
        unsupported_function_count: 0,
        salesforce_review: {
          detected: true,
          domains: [{ host: 'acme.my.salesforce.com', kind: 'my_salesforce', count: 2 }],
          aura_endpoints: [{ method: 'POST', path: '/aura', host: 'acme.my.salesforce.com', count: 1 }],
          transactions: [{ name: 'Open Account', source: 'source_transaction', request_count: 2, aura_actions: 1 }],
          correlation_confidence: 'medium',
          har_match_coverage: {
            har_provided: true,
            imported_requests: 2,
            matched_requests: 2,
            coverage_pct: 100,
          },
          native_preview: {
            script: nativeScript,
            correlations: [
              {
                name: 'sid',
                source: 'har_response',
                expression: '$.sid',
                found_in_seq: 1,
                used_in_seqs: [2],
                confidence: 0.87,
              },
            ],
          },
        },
      },
      stats: {
        total_functions: 1539,
        converted_actions: 88,
        logical_actions: 88,
        raw_request_actions: 537,
        collapsed_requests: 449,
        transaction_markers: 946,
        extractors: 1,
        think_times: 0,
        transactions: 1,
        skipped: 0,
      },
    })

    await act(async () => {
      root.render(<EnterpriseArchiveImport onEdit={onEdit} />)
    })

    const fileInputs = Array.from(container.querySelectorAll('input[type="file"]')) as HTMLInputElement[]
    const zipInput = fileInputs[0]
    const harInput = container.querySelector('input[accept=".har,.json,application/json"]') as HTMLInputElement | null
    expect(zipInput).toBeTruthy()
    expect(harInput).toBeTruthy()
    if (!zipInput || !harInput) {
      return
    }

    const zipFile = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    const harFile = new File(['{"log":{"entries":[]}}'], 'demo.har', { type: 'application/json' })
    await act(async () => {
      Object.defineProperty(zipInput, 'files', {
        configurable: true,
        value: [zipFile],
      })
      zipInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      Object.defineProperty(harInput, 'files', {
        configurable: true,
        value: [harFile],
      })
      harInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(container.textContent).toContain('HAR: demo.har')
    expect(container.textContent).toContain('demo.har')

    const checkboxes = [
      'Add default status_code assertions', 'Preserve transaction names in generated actions',
      'Use Salesforce-aware HTTP draft', 'Treat partial runtime settings as blockers',
      'Treat preserved-only runtime settings as blockers', 'Treat non-applicable runtime settings as blockers',
    ].map(text => Array.from(container.querySelectorAll('label')).find(label => label.textContent?.trim() === text)?.querySelector('input') as HTMLInputElement)
    await act(async () => {
      checkboxes[2]?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Script'))
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.validateEnterpriseArchiveImport).toHaveBeenCalledWith(zipFile, expect.objectContaining({
      har_file: harFile,
      salesforce_native: true,
    }))
    expect(container.textContent).toContain('Exact Replay')
    expect(container.textContent).toContain('Salesforce Native Preview')
    expect(container.textContent).toContain('2/2 matched (100.0%)')
    expect(container.textContent).toContain('Candidate Draft')
    expect(container.textContent).toContain('Salesforce Review')
    expect(container.textContent).toContain('Logical actions')
    expect(container.textContent).toContain('Raw requests')
    expect(container.textContent).toContain('Collapsed')
    expect(container.textContent).toContain('Transaction markers')

    const openNativePreview = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open Native Preview'))
    expect(openNativePreview).toBeTruthy()
    if (!openNativePreview) {
      return
    }
    await act(async () => {
      openNativePreview.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(nativeScript)
  })

  it('disables saving while migration readiness is blocked by the active policy', async () => {
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      script: {
        name: 'Blocked Runtime Script',
        protocol: 'http',
        actions: [{ name: 'Homepage' }],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [
        {
          key: 'runtime_settings_migration_readiness',
          title: 'Migration Readiness',
          severity: 'warning',
          summary: 'Runtime settings currently block promotion under the active policy.',
          items: ['Logging'],
        },
      ],
      repair_suggestions: [],
      summary: {
        project_file: 'Demo.usr',
        mapped_runtime_file: 'default.cfg',
        project_sections: ['Actions'],
        runtime_files: ['default.cfg'],
        migration_readiness: {
          score_pct: 72,
          blocked: true,
          summary: 'Migration readiness score 72%. Blocking runtime settings matched the selected block statuses: partial.',
          blocking_statuses: ['partial'],
          blocking_settings: [
            {
              id: 'logging',
              area: 'Logging',
              concept: 'Log level, error-only, and extended logging options',
              status: 'partial',
              runtime_files: ['default.cfg'],
            },
          ],
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })

    await act(async () => {
      root.render(<EnterpriseArchiveImport />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const saveButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked'))) as HTMLButtonElement | undefined
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    expect(saveButton.disabled).toBe(true)
    expect(container.textContent).toContain('Saving is disabled until the migration readiness blockers are resolved or the Migration Block Policy in Conversion Options is relaxed.')
    expect(container.textContent).toContain('Migration Block Policy')
    expect(container.textContent).toContain('These settings control which migration-readiness results prevent saving.')

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(apiMock.createScript).not.toHaveBeenCalled()
  })

  it('opens targeted repair suggestions in the visual editor with an action focus hint', async () => {
    const onEdit = vi.fn()

    await act(async () => {
      root.render(<EnterpriseArchiveImport onEdit={onEdit} />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const openTargetButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open Target Action In Editor'))
    expect(openTargetButton).toBeTruthy()
    if (!openTargetButton) {
      return
    }

    await act(async () => {
      openTargetButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Demo Enterprise Script Archive',
      protocol: 'http',
    }), { targetAction: 'Homepage' }, expect.any(Function), expect.any(Function))
  })

  it('locks inline runtime settings after saving the reviewed draft', async () => {
    const onEdit = vi.fn()

    await act(async () => {
      root.render(<EnterpriseArchiveImport onEdit={onEdit} />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const showUnconfigured = Array.from(container.querySelectorAll<HTMLLabelElement>('label'))
      .find(label => label.textContent?.includes('unconfigured APEX settings'))?.querySelector('input') as HTMLInputElement | undefined
    expect(showUnconfigured).toBeDefined()
    await act(async () => showUnconfigured?.click())
    const additional = container.querySelector<HTMLInputElement>('.import-runtime-summary input[aria-label="Additional APEX settings"]')
    if (additional && !additional.checked) await act(async () => additional.click())
    // The runtime table's edit action for the canonical group it opened on.
    const editHTTP = Array.from(container.querySelectorAll<HTMLButtonElement>('.import-category-editbar button')).find(button => button.textContent?.startsWith('Edit '))
    expect(editHTTP?.disabled).toBe(true)
    expect(onEdit).not.toHaveBeenCalled()
  })


  it('opens an unsupported function repair directly in the visual editor with an action focus hint', async () => {
    const onEdit = vi.fn()

    await act(async () => {
      root.render(<EnterpriseArchiveImport onEdit={onEdit} />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const openFixButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open Fix In Editor'))
    expect(openFixButton).toBeTruthy()
    if (!openFixButton) {
      return
    }

    await act(async () => {
      openFixButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Demo Enterprise Script Archive',
      protocol: 'http',
    }), { targetAction: 'Homepage' }, expect.any(Function), expect.any(Function))
  })

  it('opens imported runtime review in the visual editor with a runtime focus hint', async () => {
    const onEdit = vi.fn()

    await act(async () => {
      root.render(<EnterpriseArchiveImport onEdit={onEdit} />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const openRuntimeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open runtime settings in editor'))
    expect(openRuntimeButton).toBeTruthy()
    if (!openRuntimeButton) {
      return
    }

    await act(async () => {
      openRuntimeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Demo Enterprise Script Archive',
      protocol: 'http',
    }), { targetSection: 'runtime' }, expect.any(Function), expect.any(Function))
  })

  it('opens a runtime repair suggestion in the visual editor with a runtime focus hint', async () => {
    const onEdit = vi.fn()

    await act(async () => {
      root.render(<EnterpriseArchiveImport onEdit={onEdit} />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const openRuntimeSuggestionButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open Runtime Review In Editor'))
    expect(openRuntimeSuggestionButton).toBeTruthy()
    if (!openRuntimeSuggestionButton) {
      return
    }

    await act(async () => {
      openRuntimeSuggestionButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Demo Enterprise Script Archive',
      protocol: 'http',
    }), { targetSection: 'runtime' }, expect.any(Function), expect.any(Function))
  })







  it('opens parameter files from the summary card in the visual editor with a parameter-data focus hint', async () => {
    const onEdit = vi.fn()

    await act(async () => {
      root.render(<EnterpriseArchiveImport onEdit={onEdit} />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const openParameterFilesButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open Parameter Files In Editor'))
    expect(openParameterFilesButton).toBeTruthy()
    if (!openParameterFilesButton) {
      return
    }

    await act(async () => {
      openParameterFilesButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Demo Enterprise Script Archive',
      protocol: 'http',
    }), { targetSection: 'parameter-data', targetDataSource: 'users' }, expect.any(Function), expect.any(Function))
  })

  it('explains instead of silently ignoring an editor jump after conversion options change', async () => {
    const onEdit = vi.fn()
    await act(async () => {
      root.render(<EnterpriseArchiveImport onEdit={onEdit} />)
    })
    await flushPromises()
    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement
    await act(async () => {
      Object.defineProperty(fileInput, 'files', { configurable: true, value: [new File(['zip-content'], 'demo.zip', { type: 'application/zip' })] })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate Only')
    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))!
    await act(async () => { convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    const baseURL = container.querySelector<HTMLInputElement>('input[placeholder="Auto-detected from first URL"]')!
    await act(async () => { Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!.call(baseURL, 'https://changed.example'); baseURL.dispatchEvent(new Event('input', { bubbles: true })) })
    const openFirstDataSourceButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open First Data Source In Editor'))!
    expect(openFirstDataSourceButton.disabled).toBe(false)
    await act(async () => { openFirstDataSourceButton.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    expect(onEdit).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Conversion options changed after this review was generated. Validate the archive again before opening its draft in the Visual Editor.')
  })

  it('opens the first generated data source summary jump in the visual editor with a data source focus hint', async () => {
    const onEdit = vi.fn()

    await act(async () => {
      root.render(<EnterpriseArchiveImport onEdit={onEdit} />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const openFirstDataSourceButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open First Data Source In Editor'))
    expect(openFirstDataSourceButton).toBeTruthy()
    if (!openFirstDataSourceButton) {
      return
    }

    await act(async () => {
      openFirstDataSourceButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Demo Enterprise Script Archive',
      protocol: 'http',
    }), { targetSection: 'parameter-data', targetDataSource: 'users' }, expect.any(Function), expect.any(Function))
  })




  it('relaxes a blocked runtime migration policy and reruns the current review', async () => {
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      script: {
        name: 'Blocked Runtime Script',
        protocol: 'http',
        actions: [{ name: 'Homepage' }],
        metadata: {
          import: {
            source: 'enterprise_script_archive',
            source_script_name: 'Demo.usr',
            preserved: {
              runtime_settings_migration_readiness: {
                score_pct: 72,
                blocked: true,
                summary: 'Migration readiness score 72%. Blocking runtime settings matched the selected block statuses: partial.',
                blocking_statuses: ['partial'],
                blocking_settings: [
                  {
                    id: 'logging',
                    area: 'Logging',
                    concept: 'Log level, error-only, and extended logging options',
                    status: 'partial',
                    runtime_files: ['default.cfg'],
                  },
                ],
              },
            },
          },
        },
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [
        {
          key: 'runtime_settings_migration_readiness',
          title: 'Migration Readiness',
          severity: 'warning',
          summary: 'Runtime settings currently block promotion under the active policy.',
          items: ['Logging'],
        },
      ],
      repair_suggestions: [],
      summary: {
        project_file: 'Demo.usr',
        mapped_runtime_file: 'default.cfg',
        project_sections: ['Actions'],
        runtime_files: ['default.cfg'],
        migration_readiness: {
          score_pct: 72,
          blocked: true,
          summary: 'Migration readiness score 72%. Blocking runtime settings matched the selected block statuses: partial.',
          blocking_statuses: ['partial'],
          blocking_settings: [
            {
              id: 'logging',
              area: 'Logging',
              concept: 'Log level, error-only, and extended logging options',
              status: 'partial',
              runtime_files: ['default.cfg'],
            },
          ],
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      script: {
        name: 'Blocked Runtime Script',
        protocol: 'http',
        actions: [{ name: 'Homepage' }],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        project_file: 'Demo.usr',
        mapped_runtime_file: 'default.cfg',
        project_sections: ['Actions'],
        runtime_files: ['default.cfg'],
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Migration readiness score 100%. No imported runtime settings matched the selected block statuses: blocked, compatibility_only.',
          policy: { block_statuses: ['blocked', 'compatibility_only'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      script: {
        name: 'Blocked Runtime Script',
        protocol: 'http',
        actions: [{ name: 'Homepage' }],
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [
        {
          key: 'runtime_settings_migration_readiness',
          title: 'Migration Readiness',
          severity: 'warning',
          summary: 'Runtime settings currently block promotion under the active policy.',
          items: ['Logging'],
        },
      ],
      repair_suggestions: [],
      summary: {
        project_file: 'Demo.usr',
        mapped_runtime_file: 'default.cfg',
        project_sections: ['Actions'],
        runtime_files: ['default.cfg'],
        migration_readiness: {
          score_pct: 72,
          blocked: true,
          summary: 'Migration readiness score 72%. Blocking runtime settings matched the selected block statuses: partial.',
          blocking_statuses: ['partial'],
          blocking_settings: [
            {
              id: 'logging',
              area: 'Logging',
              concept: 'Log level, error-only, and extended logging options',
              status: 'partial',
              runtime_files: ['default.cfg'],
            },
          ],
          policy: { block_statuses: ['blocked', 'partial', 'compatibility_only'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })

    await act(async () => {
      root.render(<EnterpriseArchiveImport />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await act(async () => {
      container.querySelectorAll<HTMLInputElement>('.lr-advanced-policy input')[0].click()
      container.querySelectorAll<HTMLInputElement>('.lr-advanced-policy input')[1].click()
    })
    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(container.textContent).toContain('Selected migration block policy: Blocked, Partial, Compatibility Only')
    expect(container.textContent).toContain('Reviewed migration block policy: Blocked, Partial, Compatibility Only')

    const relaxPolicyButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Allow partial runtime settings and refresh review'))
    expect(relaxPolicyButton).toBeTruthy()
    if (!relaxPolicyButton) {
      return
    }

    await act(async () => {
      relaxPolicyButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(2)
    expect(apiMock.importEnterpriseArchive.mock.calls[1]).toEqual([
      file,
      {
        name: undefined,
        project_id: undefined,
        base_url: undefined,
        include_assertions: true,
        preserve_transactions: true,
        migration_block_statuses: ['blocked', 'compatibility_only'],
      },
    ])

    const checkboxes = [
      'Add default status_code assertions', 'Preserve transaction names in generated actions',
      'Use Salesforce-aware HTTP draft', 'Treat partial runtime settings as blockers',
      'Treat preserved-only runtime settings as blockers', 'Treat non-applicable runtime settings as blockers',
    ].map(text => Array.from(container.querySelectorAll('label')).find(label => label.textContent?.trim() === text)?.querySelector('input') as HTMLInputElement)
    expect(checkboxes[3]?.checked).toBe(false)
    expect(container.textContent).toContain('Selected migration block policy: Blocked, Compatibility Only')
    expect(container.textContent).toContain('Reviewed migration block policy: Blocked, Compatibility Only')
    expect(container.textContent).toContain('Conversion refreshed with migration block policy: Blocked, Compatibility Only.')

    const restorePolicyButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Restore Default Policy'))
    expect(restorePolicyButton).toBeTruthy()
    if (!restorePolicyButton) {
      return
    }

    await act(async () => {
      restorePolicyButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.importEnterpriseArchive).toHaveBeenCalledTimes(3)
    expect(apiMock.importEnterpriseArchive.mock.calls[2]).toEqual([
      file,
      {
        name: undefined,
        project_id: undefined,
        base_url: undefined,
        include_assertions: true,
        preserve_transactions: true,
        migration_block_statuses: ['blocked'],
      },
    ])
    expect(checkboxes[3]?.checked).toBe(false)
    expect(container.textContent).toContain('Selected migration block policy: Blocked')
    expect(container.textContent).toContain('Reviewed migration block policy: Blocked')
    expect(container.textContent).toContain('Conversion refreshed with migration block policy: Blocked.')
  })

  it('shows pending migration policy changes until the review is refreshed', async () => {
    await act(async () => {
      root.render(<EnterpriseArchiveImport />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'demo.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    expect(container.textContent).toContain('Selected migration block policy: Blocked')

    const checkboxes = [
      'Add default status_code assertions', 'Preserve transaction names in generated actions',
      'Use Salesforce-aware HTTP draft', 'Treat partial runtime settings as blockers',
      'Treat preserved-only runtime settings as blockers', 'Treat non-applicable runtime settings as blockers',
    ].map(text => Array.from(container.querySelectorAll('label')).find(label => label.textContent?.trim() === text)?.querySelector('input') as HTMLInputElement)
    await act(async () => {
      checkboxes[3]?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.textContent).toContain('Selected migration block policy: Blocked, Partial')
    expect(container.textContent).toContain('Reviewed migration block policy: Blocked, Partial, Compatibility Only')
    expect(container.textContent).toContain('Refresh review to apply the selected migration block policy.')
  })


  it('never reaches the batch save loop with a browser import', async () => {
    apiMock.importEnterpriseArchive.mockResolvedValueOnce(executableEnterpriseResult({
      name: 'Imported TruClient Web',
      version: '1.0',
      protocol: 'browser',
      config: {
        base_url: 'https://shop.example.test',
        browser: { engine: 'chromium', headless: true },
      },
      actions: [{ name: 'Open Store', type: 'browser_navigate', url: '/store' }],
      metadata: {
        import: {
          source: 'trueclient_web',
          source_script_name: 'default.xml',
          preserved: {},
        },
      },
    }))

    await act(async () => {
      root.render(<EnterpriseArchiveImport projectId="project-1" />)
    })
    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }
    const file = new File(['zip-content'], 'truclient.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')
    await flushPromises()

    const convertButton = findButton(container, 'Save to script library')
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }
    await clickButton(convertButton)
    await flushPromises()

    // The browser-replay gate holds the archive in review, so the conversion
    // batch's save loop is never entered for a browser-protocol script. Any
    // browser-only handling inside that loop would be dead code.
    expect(apiMock.createScript).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Run draft browser replay before saving this browser script.')
    expect(container.textContent).toContain('Draft Browser Replay Validation')
  })

  it('starts draft browser replay validation for converted browser imports before save', async () => {
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      script: {
        name: 'Imported TruClient Mobile Web',
        version: '1.0',
        protocol: 'browser',
        config: {
          base_url: 'https://shop.example.test',
          browser: {
            engine: 'webkit',
            headless: true,
            device_profile: 'iphone_15_pro',
            touch_mode: true,
            orientation: 'portrait',
            viewport: { width: 393, height: 852 },
            capture_screenshots: 'on_failure',
          },
        },
        actions: [
          { name: 'Open Store', type: 'browser_navigate', url: '/store' },
        ],
        metadata: {
          import: {
            source: 'trueclient_mobile_web',
            source_script_name: 'default.xml',
            preserved: {},
          },
        },
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        project_file: 'default.xml',
        mapped_runtime_file: '',
        project_sections: [],
        runtime_files: [],
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready',
          policy: { block_statuses: ['blocked'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })
    let resolveReplayStart: ((value: {
      script_id: string
      replay_session_id: string
      session: {
        id: string
        status: string
        group: string
        protocol: string
        current_event_index: number
      }
      warnings: string[]
    }) => void) | null = null
    apiMock.startDraftBrowserReplaySession.mockReturnValueOnce(new Promise((resolve) => {
      resolveReplayStart = resolve
    }))

    await act(async () => {
      root.render(<EnterpriseArchiveImport projectId="project-1" />)
    })

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'truclient.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(container.textContent).toContain('Draft Browser Replay Validation')
    expect(container.textContent).toContain('Not Run')

    const validateReplayButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Start Draft Browser Replay'))
    expect(validateReplayButton).toBeTruthy()
    if (!validateReplayButton) {
      return
    }

    const assertionOption = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.includes('Add default status_code assertions'))
      ?.querySelector('input') as HTMLInputElement | undefined
    expect(assertionOption).toBeTruthy()
    if (!assertionOption) {
      return
    }
    await act(async () => {
      assertionOption.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      validateReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(validateReplayButton.disabled).toBe(true)
    expect(apiMock.startDraftBrowserReplaySession).not.toHaveBeenCalled()

    await act(async () => {
      assertionOption.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(validateReplayButton.disabled).toBe(false)

    act(() => {
      validateReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      validateReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.startDraftBrowserReplaySession).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('Starting')
    expect(container.textContent).toContain('Wait for the draft browser replay to finish before saving it to the library.')
    expect(container.textContent).toContain('Review the generated script, preserved metadata, and warnings. Wait for the draft browser replay to finish before saving it to the library.')
    const startingReplayButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Starting Draft Browser Replay…')) as HTMLButtonElement | undefined
    expect(startingReplayButton).toBeDefined()
    expect(startingReplayButton?.disabled).toBe(true)
    const inProgressSaveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Draft Browser Replay In Progress')) as HTMLButtonElement | undefined
    expect(inProgressSaveButton).toBeDefined()
    expect(inProgressSaveButton?.disabled).toBe(true)

    await act(async () => {
      resolveReplayStart?.({
        script_id: '',
        replay_session_id: 'draft-browser-validation',
        session: {
          id: 'draft-browser-validation',
          status: 'running',
          group: 'default',
          protocol: 'browser',
          current_event_index: 0,
        },
        warnings: ['selector repair recommended'],
      })
    })

    await flushPromises()

    expect(apiMock.startDraftBrowserReplaySession).toHaveBeenCalledWith(expect.objectContaining({
      ignore_think_time: true,
      browser: expect.objectContaining({
        engine: 'webkit',
        headless: true,
        device_profile: 'iphone_15_pro',
        touch_mode: true,
        orientation: 'portrait',
        capture_screenshots: 'per_action',
        viewport: { width: 393, height: 852 },
      }),
      script: expect.objectContaining({
        name: 'Imported TruClient Mobile Web',
        protocol: 'browser',
        project_id: 'project-1',
      }),
    }))
    expect(container.textContent).toContain('Draft browser replay started. Review the draft browser replay session before saving it to the library.')
    expect(container.textContent).toContain('Replay Session: draft-browser-validation')
    expect(container.textContent).toContain('Replay Status: Running')
    expect(container.textContent).toContain('Replay Group: default')
    expect(container.textContent).toContain('selector repair recommended')
    expect(container.textContent).toContain('Wait for the draft browser replay to finish before saving it to the library.')
    const inProgressReplayButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Draft Browser Replay In Progress')) as HTMLButtonElement | undefined
    expect(inProgressReplayButton).toBeDefined()
    expect(inProgressReplayButton?.disabled).toBe(true)
  })

  it('clears replay-start loading on its source row after the operator switches rows', async () => {
    const resultFor = (file: File) => executableEnterpriseResult({
      name: file.name,
      version: '1.0.0',
      protocol: 'browser',
      config: { base_url: 'https://shop.example.test', browser: { engine: 'chromium', headless: true } },
      actions: [{ name: 'Open', type: 'browser_navigate', target: '/' }],
    })
    apiMock.validateEnterpriseArchiveImport.mockImplementation(async (file: File) => resultFor(file))
    apiMock.importEnterpriseArchive.mockImplementation(async (file: File) => resultFor(file))
    let resolveStart!: (value: unknown) => void
    apiMock.startDraftBrowserReplaySession.mockReturnValueOnce(new Promise(resolve => { resolveStart = resolve }))

    await act(async () => root.render(<EnterpriseArchiveImport projectId="project-1" />))
    await flushPromises()
    const fileInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [
          new File(['alpha'], 'alpha-browser.zip', { type: 'application/zip' }),
          new File(['beta'], 'beta-browser.zip', { type: 'application/zip' }),
        ],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await clickImportAction(container, 'Validate 2 Scripts')
    await clickButton(findButton(container, 'Save Ready Scripts and Continue Importing')!)
    await clickButton(findButton(container, 'Start Draft Browser Replay')!)
    expect(findButton(container, 'Starting Draft Browser Replay…')).toBeDefined()

    const betaRow = Array.from(container.querySelectorAll<HTMLElement>('.lr-file-row'))
      .find(row => row.textContent?.includes('beta-browser.zip'))!
    await act(async () => betaRow.click())
    await act(async () => {
      resolveStart({
        script_id: '',
        replay_session_id: 'alpha-replay',
        session: { id: 'alpha-replay', status: 'running', group: 'alpha', protocol: 'browser', current_event_index: 0 },
        warnings: [],
      })
      await Promise.resolve()
    })

    const alphaRow = Array.from(container.querySelectorAll<HTMLElement>('.lr-file-row'))
      .find(row => row.textContent?.includes('alpha-browser.zip'))!
    await act(async () => alphaRow.click())
    await flushPromises()

    expect(findButton(container, 'Starting Draft Browser Replay…')).toBeUndefined()
  })

  it('starts draft browser replay validation when saving a browser import for the first time', async () => {
    vi.useFakeTimers()

    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      script: {
        name: 'Imported TruClient Mobile Web',
        version: '1.0',
        protocol: 'browser',
        config: {
          base_url: 'https://shop.example.test',
          browser: {
            engine: 'webkit',
            headless: true,
            device_profile: 'iphone_15_pro',
            touch_mode: true,
            orientation: 'portrait',
            viewport: { width: 393, height: 852 },
            capture_screenshots: 'on_failure',
          },
        },
        actions: [
          {
            name: 'Open Store',
            type: 'browser_navigate',
            url: '/store',
            metadata: {
              source_selector_fallbacks: [
                { kind: 'css', value: '#store-link', confidence: 81 },
                { kind: 'xpath', value: '//a[@href="/store"]', confidence: 68 },
              ],
            },
          },
        ],
        metadata: {
          import: {
            source: 'trueclient_mobile_web',
            source_script_name: 'default.xml',
            preserved: {},
          },
        },
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        project_file: 'default.xml',
        mapped_runtime_file: '',
        project_sections: [],
        runtime_files: [],
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready',
          policy: { block_statuses: ['blocked'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })
    let resolveReplayStart: ((value: {
      script_id: string
      replay_session_id: string
      session: {
        id: string
        status: string
        group: string
        protocol: string
        current_event_index: number
      }
      warnings: string[]
    }) => void) | null = null
    apiMock.startDraftBrowserReplaySession.mockReturnValueOnce(new Promise((resolve) => {
      resolveReplayStart = resolve
    }))
    apiMock.getBrowserReplaySession.mockResolvedValueOnce({
      session: {
        id: 'draft-browser-validation',
        status: 'completed',
        group: 'default',
        protocol: 'browser',
        current_event_index: 1,
        events: [
          {
            event_id: 'event-1',
            action_index: 0,
            event_index: 0,
            phase: 'actions',
            action_name: 'Open Store',
            action_type: 'browser_navigate',
            target: '/store',
            success: true,
            started_at: '2026-01-01T00:00:00Z',
            completed_at: '2026-01-01T00:00:01Z',
            duration_ms: 1000,
            source_step_id: 'step-open-store',
            source_transaction: 'Checkout',
            screenshot_base64: 'iVBORw0KGgo=',
            dom_summary: {
              title: 'Store',
              ready_state: 'complete',
              visible_text: ['Store'],
            },
            network_entries: [
              { method: 'GET', url: 'https://shop.example.test/store', status_code: 200 },
            ],
          },
          {
            event_id: 'event-2',
            action_index: 1,
            event_index: 1,
            phase: 'actions',
            action_name: 'Add To Cart',
            action_type: 'browser_click',
            target: '#add-to-cart',
            selector: '#add-to-cart',
            success: true,
            started_at: '2026-01-01T00:00:01Z',
            completed_at: '2026-01-01T00:00:02Z',
            duration_ms: 1000,
            source_step_id: 'step-add-to-cart',
            source_transaction: 'Checkout',
            html: '<button id="add-to-cart">Add</button>',
            console_entries: [
              { level: 'info', text: 'ready' },
            ],
            network_entries: [
              { method: 'POST', url: 'https://shop.example.test/cart', status_code: 200 },
            ],
          },
        ],
      },
      warnings: ['selector repair recommended'],
    })

    try {
      await act(async () => {
        root.render(<EnterpriseArchiveImport projectId="project-1" />)
      })

      const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
      expect(fileInput).toBeTruthy()
      if (!fileInput) {
        return
      }

      const file = new File(['zip-content'], 'truclient.zip', { type: 'application/zip' })
      await act(async () => {
        Object.defineProperty(fileInput, 'files', {
          configurable: true,
          value: [file],
        })
        fileInput.dispatchEvent(new Event('change', { bubbles: true }))
      })

      await clickImportAction(container, 'Validate Only')

      const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
      expect(convertButton).toBeTruthy()
      if (!convertButton) {
        return
      }

      await act(async () => {
        convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Start Draft Browser Replay Before Saving'))
      expect(saveButton).toBeTruthy()
      if (!saveButton) {
        return
      }

      await act(async () => {
        saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      expect(apiMock.createScript).not.toHaveBeenCalled()
      expect(container.textContent).toContain('Starting')
      expect(container.textContent).toContain('Draft Browser Replay In Progress')
      expect(container.textContent).toContain('Review the generated script, preserved metadata, and warnings. Wait for the draft browser replay to finish before saving it to the library.')
      expect(container.textContent).toContain('Wait for the draft browser replay to finish before saving it to the library.')

      await act(async () => {
        resolveReplayStart?.({
          script_id: '',
          replay_session_id: 'draft-browser-validation',
          session: {
            id: 'draft-browser-validation',
            status: 'running',
            group: 'default',
            protocol: 'browser',
            current_event_index: 0,
          },
          warnings: ['selector repair recommended'],
        })
      })

      await flushPromises()

      expect(apiMock.startDraftBrowserReplaySession).toHaveBeenCalledWith(expect.objectContaining({
        ignore_think_time: true,
        browser: expect.objectContaining({
          engine: 'webkit',
          headless: true,
          device_profile: 'iphone_15_pro',
          touch_mode: true,
          orientation: 'portrait',
          capture_screenshots: 'per_action',
          viewport: { width: 393, height: 852 },
        }),
        script: expect.objectContaining({
          name: 'Imported TruClient Mobile Web',
          protocol: 'browser',
          project_id: 'project-1',
        }),
      }))
      expect(container.textContent).toContain('Draft browser replay started. Review the draft browser replay session before saving it to the library.')
      expect(container.textContent).toContain('Replay Session: draft-browser-validation')
      expect(container.textContent).toContain('Replay Status: Running')
      expect(container.textContent).toContain('Replay Group: default')
      expect(container.textContent).toContain('Draft Browser Replay In Progress')
      expect(container.textContent).toContain('Wait for the draft browser replay to finish before saving it to the library.')

      await act(async () => {
        vi.advanceTimersByTime(2000)
      })

      await flushPromises()

      expect(apiMock.getBrowserReplaySession).toHaveBeenCalledWith('draft-browser-validation')
      expect(container.textContent).toContain('Replay Status: Completed')
      expect(container.textContent).toContain('The latest draft browser replay completed. Review the draft browser replay results before saving it to the library.')
      expect(container.textContent).toContain('Replay Evidence')
      expect(container.textContent).toContain('2 actions')
      expect(container.textContent).toContain('2 passed / 0 failed')
      expect(container.textContent).toContain('1 screenshot')
      expect(container.textContent).toContain('2 DOM/HTML captures')
      expect(container.textContent).toContain('1 console entry')
      expect(container.textContent).toContain('2 network entries')
      expect(container.textContent).toContain('2 source steps')
      expect(container.textContent).toContain('1 transaction')

      const finalSaveButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
      expect(finalSaveButton).toBeTruthy()
      if (!finalSaveButton) {
        return
      }

      await act(async () => {
        finalSaveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      expect(apiMock.createScript).toHaveBeenCalledWith(expect.objectContaining({
        name: 'Imported TruClient Mobile Web',
        protocol: 'browser',
      }), 'project-1', undefined)
      const savedScript = apiMock.createScript.mock.calls[0][0]
      const promotionReview = savedScript.metadata?.import?.preserved?.trueclient2_promotion_review
      expect(promotionReview).toMatchObject({
        schema_version: 1,
        status: 'replay_evidence_attached',
        source: 'trueclient_mobile_web',
        source_script_name: 'default.xml',
        gates: {
          review_required_actions: 0,
          javascript_review_actions: 0,
          selector_fallback_candidates: 2,
          replay_required: false,
          replay_warnings: ['selector repair recommended'],
        },
        replay_evidence: {
          session_id: 'draft-browser-validation',
          status: 'completed',
          events: 2,
          passed: 2,
          failed: 0,
          screenshots: 1,
          dom_html_captures: 2,
          console_entries: 1,
          network_entries: 2,
          source_steps: 2,
          source_transactions: 1,
        },
      })
      expect(promotionReview?.generated_at).toEqual(expect.any(String))
    } finally {
      vi.useRealTimers()
    }
  })

  it('fails a permanently missing draft replay after a bounded reconciliation window', async () => {
    vi.useFakeTimers()

    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      script: {
        name: 'Imported TruClient Mobile Web',
        version: '1.0',
        protocol: 'browser',
        config: {
          base_url: 'https://shop.example.test',
          browser: {
            engine: 'webkit',
            headless: true,
            device_profile: 'iphone_15_pro',
            touch_mode: true,
            orientation: 'portrait',
            viewport: { width: 393, height: 852 },
            capture_screenshots: 'on_failure',
          },
        },
        actions: [
          { name: 'Open Store', type: 'browser_navigate', url: '/store' },
        ],
        metadata: {
          import: {
            source: 'trueclient_mobile_web',
            source_script_name: 'default.xml',
            preserved: {},
          },
        },
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        project_file: 'default.xml',
        mapped_runtime_file: '',
        project_sections: [],
        runtime_files: [],
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready',
          policy: { block_statuses: ['blocked'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })
    apiMock.startDraftBrowserReplaySession.mockResolvedValueOnce({
      script_id: '',
      replay_session_id: 'draft-browser-validation',
      session: {
        id: 'draft-browser-validation',
        status: 'running',
        group: 'default',
        protocol: 'browser',
        current_event_index: 0,
      },
      warnings: [],
    })
    apiMock.getBrowserReplaySession.mockRejectedValue(new ApiError('not found', 404))

    try {
      await act(async () => {
        root.render(<EnterpriseArchiveImport projectId="project-1" />)
      })

      const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
      expect(fileInput).toBeTruthy()
      if (!fileInput) {
        return
      }

      const file = new File(['zip-content'], 'truclient.zip', { type: 'application/zip' })
      await act(async () => {
        Object.defineProperty(fileInput, 'files', {
          configurable: true,
          value: [file],
        })
        fileInput.dispatchEvent(new Event('change', { bubbles: true }))
      })

      await clickImportAction(container, 'Validate Only')

      const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
      expect(convertButton).toBeTruthy()
      if (!convertButton) {
        return
      }

      await act(async () => {
        convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Start Draft Browser Replay Before Saving'))
      expect(saveButton).toBeTruthy()
      if (!saveButton) {
        return
      }

      await act(async () => {
        saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      for (let attempt = 0; attempt < 5; attempt += 1) {
        await act(async () => {
          vi.advanceTimersByTime(2000)
        })
        await flushPromises()
      }

      expect(apiMock.getBrowserReplaySession).toHaveBeenCalledTimes(5)
      expect(apiMock.getBrowserReplaySession).toHaveBeenCalledWith('draft-browser-validation')
      expect(container.textContent).toContain('Replay session could not be confirmed')
      expect(container.textContent).toContain('Replay Status: Failed')
      expect(container.textContent).toContain('Rerun Draft Browser Replay Before Saving')
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows a start-specific replay error when the draft browser replay fails to start', async () => {
    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      script: {
        name: 'Imported TruClient Mobile Web',
        version: '1.0',
        protocol: 'browser',
        config: {
          base_url: 'https://shop.example.test',
          browser: {
            engine: 'webkit',
            headless: true,
            device_profile: 'iphone_15_pro',
            touch_mode: true,
            orientation: 'portrait',
            viewport: { width: 393, height: 852 },
            capture_screenshots: 'on_failure',
          },
        },
        actions: [
          { name: 'Open Store', type: 'browser_navigate', url: '/store' },
        ],
        metadata: {
          import: {
            source: 'trueclient_mobile_web',
            source_script_name: 'default.xml',
            preserved: {},
          },
        },
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        project_file: 'default.xml',
        mapped_runtime_file: '',
        project_sections: [],
        runtime_files: [],
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready',
          policy: { block_statuses: ['blocked'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })
    apiMock.startDraftBrowserReplaySession.mockRejectedValueOnce(
      Object.assign(new Error('Draft browser replay failed to start'), { status: 422 }),
    )

    await act(async () => {
      root.render(<EnterpriseArchiveImport projectId="project-1" />)
    })

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'truclient.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('button')).find(button => (button.textContent?.includes('Save to script library') || button.textContent?.includes('Save draft') || button.textContent?.includes('Save draft — execution blocked')))
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const startReplayButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Start Draft Browser Replay'))
    expect(startReplayButton).toBeTruthy()
    if (!startReplayButton) {
      return
    }

    await act(async () => {
      startReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(container.textContent).toContain('Draft browser replay failed to start')
    expect(container.textContent).toContain('Start Draft Browser Replay')
    expect(container.textContent).toContain('Not Run')

    vi.useFakeTimers()
    try {
      apiMock.startDraftBrowserReplaySession.mockRejectedValueOnce(new Error('connection reset'))
      apiMock.getBrowserReplaySession.mockImplementationOnce(async (replaySessionId: string) => ({
        session: {
          id: replaySessionId,
          status: 'completed',
          group: 'Imported TruClient Mobile Web-replay',
          protocol: 'browser',
          current_event_index: 0,
          completed_at: '2026-07-23T12:00:00Z',
          events: [],
        },
        warnings: [],
      }))

      const retryButton = Array.from(container.querySelectorAll<HTMLButtonElement>('button'))
        .find(button => button.textContent?.includes('Start Draft Browser Replay'))
      expect(retryButton).toBeDefined()
      await act(async () => {
        retryButton?.click()
      })
      await flushPromises()

      const replayCalls = apiMock.startDraftBrowserReplaySession.mock.calls
      const payload = replayCalls[replayCalls.length - 1]?.[0]
      expect(payload.replay_session_id).toMatch(/^[0-9a-f-]{36}$/)
      expect(container.textContent).toContain(`Replay Session: ${payload.replay_session_id}`)
      expect(container.textContent).toContain('Confirming the accepted replay session')

      await act(async () => {
        vi.advanceTimersByTime(2000)
      })
      await flushPromises()

      expect(apiMock.getBrowserReplaySession).toHaveBeenCalledWith(payload.replay_session_id)
      expect(container.textContent).toContain('Replay Status: Completed')
    } finally {
      vi.useRealTimers()
    }
  })

  it('identifies required browser replay in the validation action', async () => {
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
      script: {
        name: 'Imported TruClient Mobile Web',
        version: '1.0',
        protocol: 'browser',
        config: {
          base_url: 'https://shop.example.test',
          browser: {
            engine: 'webkit',
            headless: true,
            device_profile: 'iphone_15_pro',
            touch_mode: true,
            orientation: 'portrait',
            viewport: { width: 393, height: 852 },
            capture_screenshots: 'on_failure',
          },
        },
        actions: [
          { name: 'Open Store', type: 'browser_navigate', url: '/store' },
        ],
      },
      warnings: ['validation review'],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        project_file: 'default.xml',
        mapped_runtime_file: '',
        project_sections: [],
        runtime_files: [],
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready',
          policy: { block_statuses: ['blocked'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })

    await act(async () => {
      root.render(<EnterpriseArchiveImport projectId="project-1" />)
    })

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'truclient.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Script'))
    expect(validateButton).toBeTruthy()
    if (!validateButton) {
      return
    }

    await act(async () => {
      validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const convertValidationButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Continue to browser replay'))
    expect(convertValidationButton).toBeDefined()
    expect(Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Start Draft Browser Replay Before Saving'))).toBeUndefined()
    expect(container.textContent).toContain('Continue to conversion and required draft browser replay before saving.')
  })

  it('shows rerun copy after a browser validation replay fails', async () => {
    vi.useFakeTimers()

    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
      script: {
        name: 'Imported TruClient Mobile Web',
        version: '1.0',
        protocol: 'browser',
        config: {
          base_url: 'https://shop.example.test',
          browser: {
            engine: 'webkit',
            headless: true,
            device_profile: 'iphone_15_pro',
            touch_mode: true,
            orientation: 'portrait',
            viewport: { width: 393, height: 852 },
            capture_screenshots: 'on_failure',
          },
        },
        actions: [
          { name: 'Open Store', type: 'browser_navigate', url: '/store' },
        ],
      },
      warnings: ['validation review'],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [],
      summary: {
        project_file: 'default.xml',
        mapped_runtime_file: '',
        project_sections: [],
        runtime_files: [],
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready',
          policy: { block_statuses: ['blocked'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })
    apiMock.importEnterpriseArchive.mockImplementationOnce(() => apiMock.validateEnterpriseArchiveImport.mock.results[0]?.value)
    apiMock.startDraftBrowserReplaySession.mockResolvedValueOnce({
      script_id: '',
      replay_session_id: 'draft-browser-validation',
      session: {
        id: 'draft-browser-validation',
        status: 'running',
        group: 'default',
        protocol: 'browser',
        current_event_index: 0,
      },
      warnings: [],
    })
    apiMock.startDraftBrowserReplaySession.mockResolvedValueOnce({
      script_id: '',
      replay_session_id: 'draft-browser-validation-rerun',
      session: {
        id: 'draft-browser-validation-rerun',
        status: 'running',
        group: 'default',
        protocol: 'browser',
        current_event_index: 0,
      },
      warnings: [],
    })
    apiMock.getBrowserReplaySession.mockResolvedValueOnce({
      session: {
        id: 'draft-browser-validation',
        status: 'failed',
        group: 'default',
        protocol: 'browser',
        current_event_index: 1,
      },
      warnings: [],
    })

    try {
      await act(async () => {
        root.render(<EnterpriseArchiveImport projectId="project-1" />)
      })

      const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
      expect(fileInput).toBeTruthy()
      if (!fileInput) {
        return
      }

      const file = new File(['zip-content'], 'truclient.zip', { type: 'application/zip' })
      await act(async () => {
        Object.defineProperty(fileInput, 'files', {
          configurable: true,
          value: [file],
        })
        fileInput.dispatchEvent(new Event('change', { bubbles: true }))
      })

      const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Script'))
      expect(validateButton).toBeTruthy()
      if (!validateButton) {
        return
      }

      await act(async () => {
        validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Continue to browser replay'))
      expect(convertButton).toBeTruthy()
      if (!convertButton) {
        return
      }

      await act(async () => {
        convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      const replayFirstSaveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Start Draft Browser Replay Before Saving'))
      expect(replayFirstSaveButton).toBeTruthy()
      if (!replayFirstSaveButton) {
        return
      }

      await act(async () => {
        replayFirstSaveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      await act(async () => {
        vi.advanceTimersByTime(2000)
      })

      await flushPromises()

      expect(apiMock.getBrowserReplaySession).toHaveBeenCalledWith('draft-browser-validation')
      expect(container.textContent).toContain('Replay Status: Failed')
      expect(container.textContent).toContain('Rerun Draft Browser Replay Before Saving')
      expect(container.textContent).toContain('Rerun a draft browser replay before saving it to the library.')
      expect(container.textContent).toContain('Rerun a draft browser replay against the converted browser script before saving it to the library.')

      const rerunReplayButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Rerun Draft Browser Replay')
      expect(rerunReplayButton).toBeTruthy()
      if (!rerunReplayButton) {
        return
      }

      await act(async () => {
        rerunReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      expect(apiMock.startDraftBrowserReplaySession).toHaveBeenCalledTimes(2)
      expect(container.textContent).toContain('Draft browser replay restarted. Review the refreshed draft browser replay session before saving it to the library.')
      expect(container.textContent).toContain('Replay Session: draft-browser-validation-rerun')
      expect(container.textContent).toContain('Replay Status: Running')
    } finally {
      vi.useRealTimers()
    }
  })

  it('preserves rerun replay copy when a replay rerun fails to start', async () => {
    vi.useFakeTimers()
    apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
      script: {
        name: 'Validated Browser Script',
        version: '1.0',
        protocol: 'browser',
        config: {
          base_url: 'https://example.com',
          browser: {
            engine: 'chromium',
          },
        },
        steps: [{
          id: 'step-1',
          name: 'Open page',
          action: { type: 'goto', url: 'https://example.com' },
        }],
      },
      warnings: [],
      review_sections: [],
      repair_suggestions: [],
      unsupported_elements: [],
      summary: {
        migration_readiness: {
          status_counts: {},
          blocked: false,
          warnings: [],
          policy: { block_statuses: ['blocked'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })
    apiMock.importEnterpriseArchive.mockImplementationOnce(() => apiMock.validateEnterpriseArchiveImport.mock.results[0]?.value)
    apiMock.startDraftBrowserReplaySession.mockResolvedValueOnce({
      script_id: '',
      replay_session_id: 'draft-browser-validation',
      session: {
        id: 'draft-browser-validation',
        status: 'running',
        group: 'default',
        protocol: 'browser',
        current_event_index: 0,
      },
      warnings: [],
    })
    apiMock.startDraftBrowserReplaySession.mockRejectedValueOnce(
      Object.assign(new Error('Draft browser replay failed to start'), { status: 422 }),
    )
    apiMock.getBrowserReplaySession.mockResolvedValueOnce({
      session: {
        id: 'draft-browser-validation',
        status: 'failed',
        group: 'default',
        protocol: 'browser',
        current_event_index: 1,
      },
      warnings: [],
    })

    try {
      await act(async () => {
        root.render(<EnterpriseArchiveImport projectId="project-1" />)
      })

      const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
      expect(fileInput).toBeTruthy()
      if (!fileInput) {
        return
      }

      const file = new File(['zip-content'], 'truclient.zip', { type: 'application/zip' })
      await act(async () => {
        Object.defineProperty(fileInput, 'files', {
          configurable: true,
          value: [file],
        })
        fileInput.dispatchEvent(new Event('change', { bubbles: true }))
      })

      const validateButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Validate Script'))
      expect(validateButton).toBeTruthy()
      if (!validateButton) {
        return
      }

      await act(async () => {
        validateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      const convertButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Continue to browser replay'))
      expect(convertButton).toBeTruthy()
      if (!convertButton) {
        return
      }

      await act(async () => {
        convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      const replayFirstSaveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Start Draft Browser Replay Before Saving'))
      expect(replayFirstSaveButton).toBeTruthy()
      if (!replayFirstSaveButton) {
        return
      }

      await act(async () => {
        replayFirstSaveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      await act(async () => {
        vi.advanceTimersByTime(2000)
      })

      await flushPromises()

      const rerunReplayButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Rerun Draft Browser Replay')
      expect(rerunReplayButton).toBeTruthy()
      if (!rerunReplayButton) {
        return
      }

      await act(async () => {
        rerunReplayButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      })

      await flushPromises()

      expect(apiMock.startDraftBrowserReplaySession).toHaveBeenCalledTimes(2)
      expect(container.textContent).toContain('Draft browser replay failed to start')
      expect(container.textContent).toContain('Replay Status: Failed')
      expect(container.textContent).toContain('Replay Session: draft-browser-validation')
      expect(container.textContent).toContain('Rerun Draft Browser Replay')
      expect(container.textContent).toContain('Rerun Draft Browser Replay Before Saving')
    } finally {
      vi.useRealTimers()
    }
  })

  it('opens a browser replay repair suggestion in the visual editor without an additional focus hint', async () => {
    const onEdit = vi.fn()

    apiMock.importEnterpriseArchive.mockResolvedValueOnce({
      script: {
        name: 'Imported TruClient Mobile Web',
        version: '1.0',
        protocol: 'browser',
        config: {
          base_url: 'https://shop.example.test',
          browser: {
            engine: 'webkit',
            headless: true,
            device_profile: 'iphone_15_pro',
            touch_mode: true,
            orientation: 'portrait',
            viewport: { width: 393, height: 852 },
            capture_screenshots: 'on_failure',
          },
        },
        actions: [
          { name: 'Open Store', type: 'browser_navigate', url: '/store' },
        ],
        metadata: {
          import: {
            source: 'trueclient_mobile_web',
            source_script_name: 'default.xml',
            preserved: {},
          },
        },
      },
      warnings: [],
      unsupported_elements: [],
      assumptions: [],
      review_sections: [],
      repair_suggestions: [
        {
          id: 'browser:replay-validation',
          category: 'replay',
          severity: 'warning',
          title: 'Run browser replay before saving as production-ready',
          description: 'Imported browser scripts depend on source selectors, waits, and device assumptions that should be verified against a live page.',
          action: 'Open the imported draft in the visual editor and run browser replay. Update selectors or waits for any failed action.',
        },
      ],
      summary: {
        project_file: 'default.xml',
        mapped_runtime_file: '',
        project_sections: [],
        runtime_files: [],
        migration_readiness: {
          score_pct: 100,
          blocked: false,
          summary: 'Ready',
          policy: { block_statuses: ['blocked'] },
        },
        unsupported_function_count: 0,
      },
      stats: {
        total_functions: 1,
        converted_actions: 1,
        extractors: 0,
        think_times: 0,
        transactions: 0,
        skipped: 0,
      },
    })

    await act(async () => {
      root.render(<EnterpriseArchiveImport onEdit={onEdit} />)
    })

    await flushPromises()

    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(fileInput).toBeTruthy()
    if (!fileInput) {
      return
    }

    const file = new File(['zip-content'], 'truclient.zip', { type: 'application/zip' })
    await act(async () => {
      Object.defineProperty(fileInput, 'files', {
        configurable: true,
        value: [file],
      })
      fileInput.dispatchEvent(new Event('change', { bubbles: true }))
    })

    await clickImportAction(container, 'Validate Only')

    const convertButton = Array.from(container.querySelectorAll('.script-import-review-actions button')).find(button => button.textContent?.trim() === 'Save draft')
    expect(convertButton).toBeTruthy()
    if (!convertButton) {
      return
    }

    await act(async () => {
      convertButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(container.textContent).toContain('Run draft browser replay before saving it to the library')
    expect(container.textContent).toContain('Open the imported draft in the visual editor and run draft browser replay. Update selectors or waits for any failed action.')

    const openImportedScriptButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Open draft in Visual Editor'))
    expect(openImportedScriptButton).toBeTruthy()
    if (!openImportedScriptButton) {
      return
    }

    await act(async () => {
      openImportedScriptButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Imported TruClient Mobile Web',
      protocol: 'browser',
    }), undefined, expect.any(Function), expect.any(Function))
  })

  it('rejects oversized archives (>100 MiB) and oversized folders before validation requests', async () => {
    await act(async () => root.render(<EnterpriseArchiveImport />))
    const archiveInput = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
    const hugeArchive = new File(['zip'], 'huge-vugen.zip', { type: 'application/zip' })
    Object.defineProperty(hugeArchive, 'size', { configurable: true, value: 100 * 1024 * 1024 + 1 })

    await act(async () => {
      Object.defineProperty(archiveInput, 'files', { configurable: true, value: [hugeArchive] })
      archiveInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('100.0 MB')
    expect(apiMock.validateEnterpriseArchiveImport).not.toHaveBeenCalled()

    const hugeFolderFile = new File(['Action(){}'], 'Action.c')
    Object.defineProperty(hugeFolderFile, 'size', { configurable: true, value: 100 * 1024 * 1024 + 1 })
    Object.defineProperty(hugeFolderFile, 'webkitRelativePath', { configurable: true, value: 'HugeFolder/Action.c' })
    const usrFile = new File(['[General]\nType=Multi'], 'HugeFolder.usr')
    Object.defineProperty(usrFile, 'webkitRelativePath', { configurable: true, value: 'HugeFolder/HugeFolder.usr' })
    const folderInput = container.querySelector<HTMLInputElement>('input[type="file"][webkitdirectory]')!

    await act(async () => {
      Object.defineProperty(folderInput, 'files', { configurable: true, value: [usrFile, hugeFolderFile] })
      folderInput.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('100.0 MB')
  })

  it('queues folder initialFiles cleanly and surfaces 1-click cross-importer handoffs and replay-log diagnostics', async () => {
    const folderUsr = new File(['[General]\nType=Multi'], 'BB_BuyFlow.usr')
    Object.defineProperty(folderUsr, 'webkitRelativePath', { configurable: true, value: 'BB_BuyFlow_21OctRel/BB_BuyFlow.usr' })
    const folderAction = new File(['Action(){}'], 'Action.c')
    Object.defineProperty(folderAction, 'webkitRelativePath', { configurable: true, value: 'BB_BuyFlow_21OctRel/Action.c' })

    const onHandoff = vi.fn()
    await act(async () => {
      root.render(<EnterpriseArchiveImport initialFiles={[folderUsr, folderAction]} onHandoffFilesToImporter={onHandoff} />)
    })
    await flushPromises()
    expect(container.textContent).toContain('1 source queued')
    expect(container.textContent).toContain('BB_BuyFlow_21OctRel')

    const ramlZip = new File([storedZipFixture(['api.raml', 'exchange.json'])], 'billing-raml.zip', { type: 'application/zip' })
    const handoffView = document.createElement('div')
    document.body.appendChild(handoffView)
    const handoffRoot = createRoot(handoffView)
    try {
      await act(async () => {
        handoffRoot.render(<EnterpriseArchiveImport initialFiles={[ramlZip]} onHandoffFilesToImporter={onHandoff} />)
      })
      await settle(() => Boolean(handoffView.querySelector('.lr-cross-importer-handoff')))
      const ramlBtn = Array.from(handoffView.querySelectorAll<HTMLButtonElement>('.lr-cross-importer-handoff button'))
        .find(button => button.textContent?.includes('Open in RAML Importer'))
      expect(ramlBtn).toBeTruthy()
      await act(async () => { ramlBtn!.click() })
      expect(onHandoff).toHaveBeenCalledWith('raml', [ramlZip], undefined)

      const logOnlyZip = new File([storedZipFixture(['S02_iPad_WirelessCRP_V0.5.txt'])], 'S02_iPad_WirelessCRP_V0.5.zip', { type: 'application/zip' })
      const logView = document.createElement('div')
      document.body.appendChild(logView)
      const logRoot = createRoot(logView)
      try {
        await act(async () => {
          logRoot.render(<EnterpriseArchiveImport initialFiles={[logOnlyZip]} onHandoffFilesToImporter={onHandoff} />)
        })
        await settle(() => Boolean(logView.querySelector('.lr-replay-log-only-notice')))
        expect(logView.querySelector('.lr-replay-log-only-notice')?.textContent).toContain('Replay log only')
        expect(logView.querySelector('.lr-replay-log-only-notice')?.textContent).toContain('S02_iPad_WirelessCRP_V0.5.txt')
        const validateBtn = Array.from(logView.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent?.includes('Validate'))
        await settle(() => validateBtn?.disabled === true)
        expect(validateBtn?.disabled).toBe(true)
      } finally {
        await act(async () => logRoot.unmount())
        logView.remove()
      }
    } finally {
      await act(async () => handoffRoot.unmount())
      handoffView.remove()
    }
  })

  it('enforces 100 MiB archive-HAR, 64 MiB supplemental, and 100 MiB combined archive upload limits', async () => {
    const MiB = 1024 * 1024
    const view = document.createElement('div')
    document.body.appendChild(view)
    const viewRoot = createRoot(view)
    try {
      const archive = new File([storedZipFixture(['Shop.usr', 'Action.c'])], 'Shop.zip', { type: 'application/zip' })
      Object.defineProperty(archive, 'size', { configurable: true, value: 60 * MiB })
      await act(async () => {
        viewRoot.render(<EnterpriseArchiveImport initialFiles={[archive]} />)
      })
      await settle(() => view.querySelectorAll('.lr-file-row').length === 1)

      const harInput = view.querySelector<HTMLInputElement>('input[accept*=".har"]')!
      const oversizeHar = new File(['{}'], 'huge-replay.har', { type: 'application/json' })
      Object.defineProperty(oversizeHar, 'size', { configurable: true, value: 120 * MiB })
      await act(async () => {
        Object.defineProperty(harInput, 'files', { configurable: true, value: [oversizeHar] })
        harInput.dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(view.querySelector('[role="alert"]')?.textContent).toContain('100.0 MB')

      const suppInput = view.querySelector<HTMLInputElement>('input[accept*=".jar"]')!
      const oversizeSupp = new File(['jar'], 'huge-lib.jar', { type: 'application/java-archive' })
      Object.defineProperty(oversizeSupp, 'size', { configurable: true, value: 65 * MiB })
      await act(async () => {
        Object.defineProperty(suppInput, 'files', { configurable: true, value: [oversizeSupp] })
        suppInput.dispatchEvent(new Event('change', { bubbles: true }))
      })
      expect(view.querySelector('[role="alert"]')?.textContent).toContain('64.0 MB')

      const combinedOverSupp = new File(['jar'], 'extra-deps.jar', { type: 'application/java-archive' })
      Object.defineProperty(combinedOverSupp, 'size', { configurable: true, value: 45 * MiB })
      await act(async () => {
        Object.defineProperty(suppInput, 'files', { configurable: true, value: [combinedOverSupp] })
        suppInput.dispatchEvent(new Event('change', { bubbles: true }))
      })
      const alertText = view.querySelector('[role="alert"]')?.textContent || ''
      expect(alertText).toContain('100.0 MB')
      expect(alertText).toContain('combined')
    } finally {
      await act(async () => viewRoot.unmount())
      view.remove()
    }
  })

  it('splits mixed initialFiles into separate unpacked folder sources and standalone ZIP archives, and suppresses handoff banners on archive_collection members', async () => {
    const view = document.createElement('div')
    document.body.appendChild(view)
    const viewRoot = createRoot(view)
    const withRelPath = (content: string, name: string, relPath: string) => {
      const file = new File([content], name)
      Object.defineProperty(file, 'webkitRelativePath', { configurable: true, value: relPath })
      return file
    }
    try {
      const mixedInitial = [
        withRelPath('[General]\nType=Multi', 'ScriptA.usr', 'FolderA/ScriptA.usr'),
        withRelPath('Action(){return 0;}', 'Action.c', 'FolderA/Action.c'),
        withRelPath('[General]\nType=Multi', 'ScriptB.usr', 'FolderB/ScriptB.usr'),
        withRelPath('Action(){return 0;}', 'Action.c', 'FolderB/Action.c'),
        new File([storedZipFixture(['Third.usr', 'Action.c'])], 'Third.zip', { type: 'application/zip' }),
      ]
      await act(async () => {
        viewRoot.render(<EnterpriseArchiveImport initialFiles={mixedInitial} />)
      })
      await settle(() => view.querySelectorAll('.lr-file-row').length === 3)
      expect(view.textContent).toContain('3 sources queued')

      const collectionZip = new File([storedZipFixture(['FolderA/Plan.jmx', 'FolderB/Other.usr'])], 'collection.zip', { type: 'application/zip' })
      apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
        archive_collection: true,
        archives: [
          {
            source_name: 'JMeterSub.USZ',
            source_size: 1024,
            response: {
              ...executableEnterpriseResult({ name: 'JMeterSub', protocol: 'http', actions: [{ name: 'Home' }] }),
              canonical_source_protocol: 'jmeter',
            },
          },
          {
            source_name: 'Web.USZ',
            source_size: 1024,
            response: executableEnterpriseResult({ name: 'Web', protocol: 'http', actions: [{ name: 'Home' }] }),
          },
        ],
      })
      await act(async () => {
        viewRoot.render(<EnterpriseArchiveImport key="collection" initialFiles={[collectionZip]} onHandoffFilesToImporter={vi.fn()} />)
      })
      await settle(() => view.querySelectorAll('.lr-file-row').length === 1)
      await clickImportAction(view, 'Validate Only')
      await settle(() => view.querySelectorAll('.lr-file-row').length === 2)
      expect(view.querySelector('.lr-cross-importer-handoff')).toBeNull()
    } finally {
      await act(async () => viewRoot.unmount())
      view.remove()
    }
  })

  it('preserves an oversized archive error when a mixed initialFiles batch also queues a valid folder', async () => {
    const MiB = 1024 * 1024
    const view = document.createElement('div')
    document.body.appendChild(view)
    const viewRoot = createRoot(view)
    const withRelPath = (content: string, name: string, relPath: string) => {
      const file = new File([content], name)
      Object.defineProperty(file, 'webkitRelativePath', { configurable: true, value: relPath })
      return file
    }
    try {
      const oversizeZip = new File([storedZipFixture(['TooBig.usr', 'Action.c'])], 'Oversize.zip', { type: 'application/zip' })
      Object.defineProperty(oversizeZip, 'size', { configurable: true, value: 105 * MiB })
      const validFolder = [
        withRelPath('[General]\nType=Multi', 'ScriptA.usr', 'FolderA/ScriptA.usr'),
        withRelPath('Action(){return 0;}', 'Action.c', 'FolderA/Action.c'),
      ]

      await act(async () => {
        viewRoot.render(<EnterpriseArchiveImport key="mixed-error" initialFiles={[oversizeZip, ...validFolder]} />)
      })
      await settle(() => view.querySelectorAll('.lr-file-row').length === 1)
      expect(view.textContent).toContain('FolderA')
      expect(view.querySelector('[role="alert"]')?.textContent).toContain('100.0 MB')
    } finally {
      await act(async () => viewRoot.unmount())
      view.remove()
    }
  })

  it('counts the full parent archiveFile size when rejecting an oversized supplemental attachment on an archiveMember', async () => {
    const MiB = 1024 * 1024
    const view = document.createElement('div')
    document.body.appendChild(view)
    const viewRoot = createRoot(view)
    try {
      const largeCollectionZip = new File([storedZipFixture(['FolderA/First.usr', 'FolderB/Second.usr'])], 'collection.zip', { type: 'application/zip' })
      Object.defineProperty(largeCollectionZip, 'size', { configurable: true, value: 70 * MiB })
      apiMock.validateEnterpriseArchiveImport.mockResolvedValueOnce({
        archive_collection: true,
        archives: [
          {
            source_name: 'First.USZ',
            source_size: 1024,
            response: executableEnterpriseResult({ name: 'First', protocol: 'http', actions: [{ name: 'Home' }] }),
          },
          {
            source_name: 'Second.USZ',
            source_size: 1024,
            response: executableEnterpriseResult({ name: 'Second', protocol: 'http', actions: [{ name: 'Home' }] }),
          },
        ],
      })

      await act(async () => {
        viewRoot.render(<EnterpriseArchiveImport key="member-size" initialFiles={[largeCollectionZip]} />)
      })
      await settle(() => view.querySelectorAll('.lr-file-row').length === 1)
      await clickImportAction(view, 'Validate Only')
      await settle(() => view.querySelectorAll('.lr-file-row').length === 2)

      const suppInput = view.querySelector<HTMLInputElement>('input[accept*=".jar"]')!
      const extraJar = new File(['jar'], 'deps.jar', { type: 'application/java-archive' })
      Object.defineProperty(extraJar, 'size', { configurable: true, value: 40 * MiB })
      await act(async () => {
        Object.defineProperty(suppInput, 'files', { configurable: true, value: [extraJar] })
        suppInput.dispatchEvent(new Event('change', { bubbles: true }))
      })

      const alertText = view.querySelector('[role="alert"]')?.textContent || ''
      expect(alertText).toContain('100.0 MB')
      expect(alertText).toContain('combined')
    } finally {
      await act(async () => viewRoot.unmount())
      view.remove()
    }
  })

  it('refreshes hosted right-rail ImportConversionDetails actions when folderId and queue items change', async () => {
    await import('./ImportReviewRailPanel')
    const view = document.createElement('div')
    document.body.appendChild(view)
    const viewRoot = createRoot(view)
    try {
      const store = createImportReviewRailStore()
      const onEditInitial = vi.fn()
      const onEditReplaced = vi.fn()
      const archiveA = new File([storedZipFixture(['First.usr'])], 'First.usz', { type: 'application/octet-stream' })
      const archiveB = new File([storedZipFixture(['Second.usr'])], 'Second.usz', { type: 'application/octet-stream' })
      const initialArchiveFiles = [archiveA, archiveB]
      apiMock.validateEnterpriseArchiveImport
        .mockResolvedValueOnce(
          executableEnterpriseResult(
            { name: 'First', protocol: 'http', actions: [{ name: 'Home' }] },
            {
              unsupported_elements: ['lr_custom_fn'],
              review_sections: [
                {
                  key: 'unsupported_elements',
                  title: 'Unsupported Elements',
                  severity: 'warning',
                  summary: 'Custom C calls need review.',
                  items: ['lr_custom_fn'],
                },
              ],
              repair_suggestions: [
                {
                  id: 'rep-1',
                  category: 'unsupported',
                  severity: 'warning',
                  title: 'Replace lr_custom_fn',
                  description: 'Unsupported custom call.',
                  action: 'Edit in Visual Editor.',
                  target_action: 'Home',
                },
              ],
            },
          ),
        )
        .mockRejectedValueOnce(new Error('Corrupt archive'))

      function HostedEnterpriseHarness({ folderId, onEdit }: { folderId: string | null; onEdit: typeof onEditInitial }) {
        return (
          <ImportReviewRailStoreContext.Provider value={store}>
            <ImportReviewRailHostContext.Provider value={{ hosted: true, railCollapsed: false, reviewPanelVisible: true, openRailReview: vi.fn(), destinationLabel: folderId || 'Project root' }}>
              <div className="scripts-import-layout">
                <EnterpriseArchiveImport initialFiles={initialArchiveFiles} projectId="project-1" folderId={folderId} onEdit={onEdit} />
                <ImportRightRail
                  sourceKey="enterprise_archive"
                  collapsed={false}
                  onToggleCollapsed={vi.fn()}
                  activeTab="review"
                  onSelectTab={vi.fn()}
                  reviewRailStore={store}
                />
              </div>
            </ImportReviewRailHostContext.Provider>
          </ImportReviewRailStoreContext.Provider>
        )
      }

      await act(async () => {
        viewRoot.render(<HostedEnterpriseHarness folderId={null} onEdit={onEditInitial} />)
      })
      await settle(() => view.querySelectorAll('.lr-file-row').length === 2)
      await clickImportAction(view, 'Validate Only')
      await settle(() => view.querySelectorAll('#import-right-rail-panel-review [data-testid="import-rail-scripts"] .lr-file-row').length === 2)

      // Ensure First.usz is selected and its ImportConversionDetails renders in the right rail
      const firstRowBtn = Array.from(view.querySelectorAll<HTMLButtonElement>('#import-right-rail-panel-review [data-testid="import-rail-scripts"] .lr-file-row-select'))
        .find(btn => btn.textContent?.includes('First.usz'))!
      await clickButton(firstRowBtn)
      await settle(() => Boolean(view.querySelector('#import-right-rail-panel-review [data-testid="import-rail-extra-reference"]')))

      // Replace onEdit WITHOUT changing folderId, options, or queue items (extraReferenceKey stays unchanged),
      // and click Converter assessments -> Open Imported Script In Editor to verify getReviewSectionActions uses latestConversionDetailsActionsRef
      await act(async () => {
        viewRoot.render(<HostedEnterpriseHarness folderId={null} onEdit={onEditReplaced} />)
      })
      const railRef = view.querySelector<HTMLElement>('#import-right-rail-panel-review [data-testid="import-rail-extra-reference"]')!
      const converterAssessmentsDetails = Array.from(railRef.querySelectorAll('details'))
        .find(d => d.querySelector('summary')?.textContent?.includes('Converter assessments'))!
      expect(converterAssessmentsDetails).toBeTruthy()
      const assessmentOpenScriptBtn = Array.from(converterAssessmentsDetails.querySelectorAll<HTMLButtonElement>('button'))
        .find(btn => btn.textContent?.trim() === 'Open Imported Script In Editor')!
      expect(assessmentOpenScriptBtn).toBeTruthy()
      await clickButton(assessmentOpenScriptBtn)
      await settle(() => onEditReplaced.mock.calls.length === 1)
      expect(onEditInitial).not.toHaveBeenCalled()

      // Update folderId AND remove the failed Second.usz sibling while keeping First.usz mounted and active
      onEditReplaced.mockClear()
      await act(async () => {
        viewRoot.render(<HostedEnterpriseHarness folderId="folder-77" onEdit={onEditReplaced} />)
      })
      const removeSecondBtn = view.querySelector<HTMLButtonElement>('#import-right-rail-panel-review button[aria-label="Remove Second.usz"]')!
      expect(removeSecondBtn).toBeTruthy()
      await clickButton(removeSecondBtn)
      await settle(() => view.querySelectorAll('#import-right-rail-panel-review [data-testid="import-rail-scripts"] .lr-file-row').length === 1)

      const openScriptBtn = Array.from(railRef.querySelectorAll<HTMLButtonElement>('button'))
        .find(btn => btn.textContent?.trim() === 'Open Imported Script In Editor')!
      expect(openScriptBtn).toBeTruthy()
      await clickButton(openScriptBtn)
      await settle(() => onEditReplaced.mock.calls.length === 1)

      // Verify the editor approval callback registered by the rail button enforces the updated folderId ('folder-77')
      const onEditorQueued = onEditReplaced.mock.calls[0][3] as (approval: { sessionId: string; name: string; projectId: string; folderId: string | null }) => boolean
      expect(onEditorQueued({ sessionId: 's-stale', name: 'First', projectId: 'project-1', folderId: null })).toBe(false)
      expect(onEditorQueued({ sessionId: 's-fresh', name: 'First', projectId: 'project-1', folderId: 'folder-77' })).toBe(true)
    } finally {
      await act(async () => viewRoot.unmount())
      view.remove()
    }
  })
})

async function flushPromises() {
  await act(async () => {
    for (let index = 0; index < 8; index += 1) {
      await Promise.resolve()
    }
  })
}

function findButton(container: HTMLElement, label: string): HTMLButtonElement | undefined {
  label = label.replace(/ with \d+ secrets? to configure/, '')
  const buttons = [...Array.from(container.querySelectorAll<HTMLButtonElement>('.script-import-review-actions button')), ...Array.from(container.querySelectorAll('button'))]
  const exact = buttons.find(button => button.textContent?.includes(label))
  if (exact) return exact
  // Validation now says what the next step actually does; conversion retains
  // the save action. Existing save-flow tests cover both stages.
  const nextLabel = label.replace('Save Ready Scripts and Continue Importing', 'Save reviewed drafts')
    .replace('Save to script library', 'Save draft')
    .replace('Save and open in Visual Editor', 'Save draft and open in Visual Editor')
  return buttons.find(button => button.textContent?.includes(nextLabel))
    || (label === 'Save to script library' ? buttons.find(button => button.textContent?.includes('Save draft — execution blocked')) : undefined)
}

async function dropOnArchiveZone(container: HTMLElement, dataTransfer: unknown) {
  const drop = new Event('drop', { bubbles: true, cancelable: true })
  Object.defineProperty(drop, 'dataTransfer', { value: dataTransfer })
  await act(async () => {
    container.querySelector('.lr-dropzone')?.dispatchEvent(drop)
  })
  await flushPromises()
}

// A dropped folder as browsers expose it: FileSystem entries, read in batches.
function droppedFolder(name: string, fileNames: string[]) {
  const fileEntry = (fileName: string) => ({ isFile: true, isDirectory: false, name: fileName, file: (resolve: (file: File) => void) => resolve(new File([fileName], fileName)) })
  const folder = {
    isFile: false,
    isDirectory: true,
    name,
    createReader: () => {
      let read = false
      return { readEntries: (resolve: (entries: unknown[]) => void) => { resolve(read ? [] : fileNames.map(fileEntry)); read = true } }
    },
  }
  return { items: [{ kind: 'file', webkitGetAsEntry: () => folder, getAsFile: () => null }], files: [] }
}

async function clickButton(button: HTMLButtonElement) {
  await act(async () => {
    button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
  await flushPromises()
}

async function clickImportAction(container: HTMLElement, label: string) {
  const button = findButton(container, label) || (label === 'Validate Only' ? findButton(container, 'Validate') : undefined)
  expect(button).toBeTruthy()
  if (!button) return null
  await clickButton(button)
  return button
}

async function addArchiveFiles(container: HTMLElement, files: File[]) {
  const input = container.querySelector<HTMLInputElement>('input[type="file"][accept*=".usz"]')!
  await act(async () => {
    Object.defineProperty(input, 'files', { configurable: true, value: files })
    input.dispatchEvent(new Event('change', { bubbles: true }))
  })
}

async function selectQueueItem(container: HTMLElement, fileName: string) {
  const row = Array.from(container.querySelectorAll<HTMLButtonElement>('.lr-file-row-select')).find(button => button.textContent?.includes(fileName))
  expect(row).toBeTruthy()
  await clickButton(row!)
}

// Stubbed fetch responses settle over macrotasks, unlike the mocked API calls.
async function settle(done: () => boolean, attempts = 50) {
  for (let attempt = 0; attempt < attempts && !done(); attempt += 1) {
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
  }
  expect(done()).toBe(true)
}

// Applies the selected draft's guided TLS repair (see stubTLSRepairEndpoints)
// and waits for the repaired candidate's own inspection to finish.
async function applyGuidedTLSRepair(container: HTMLElement) {
  const checking = () => container.textContent?.includes('Checking repair requirements') === true
  const tlsIssue = () => Array.from(container.querySelectorAll<HTMLButtonElement>('.lr-issue-row')).find(row => row.textContent?.includes('Choose supported TLS settings'))
  await settle(() => Boolean(tlsIssue()) && !checking())
  await clickButton(tlsIssue()!)
  await settle(() => Boolean(findButton(container, 'Preview repair')))
  await clickButton(findButton(container, 'Preview repair')!)
  await settle(() => Boolean(findButton(container, 'Apply reviewed repair')))
  await clickButton(findButton(container, 'Apply reviewed repair')!)
  await settle(() => container.textContent?.includes('Repair applied.') === true && !checking())
}
