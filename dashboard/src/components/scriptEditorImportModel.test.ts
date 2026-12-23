import { describe, expect, it } from 'vitest'
import type {
  ScriptActionDefinition,
  ScriptDefinition,
  ScriptImportMetadata,
  SourceArchiveReview,
} from '../types/scripts'
import { EMPTY_SCRIPT } from './scriptEditorUtils'
import {
  readImportedRuntimeSettingDispositions,
} from './scriptEditorRuntimeSettingsModel'
import {
  runtimeSettingRows,
} from './importRuntimeSettingsModel'
import {
  applyValidationRuntimeSettingsMetadata,
  buildImportedCorrelationFocusTargets,
  buildImportedDraftDiffSummary,
  buildImportedParameterFileMappings,
  buildWeb2ObjectDescriptorReview,
  findActionIndexByImportedLocation,
  findActionIndexByName,
  findDataSourceIndexByName,
  findFirstParameterIndexByDataSource,
  findImportedParameterMappingDataSourceIndex,
  findSourceMappingForAction,
  formatImportedLocationLabel,
  formatImportParameterMapping,
  formatPromotionCount,
  formatRuntimeSettingStatusLabel,
  formatTrueClientPromotionStatus,
  getImportSummary,
  getImportedRuntimeSectionId,
  normalizeParameterDataLookup,
  readImportedJavaVMParameters,
  readSourceReview,
  readTrueClientPromotionReview,
  withRefreshedRuntimeReadiness,
} from './scriptEditorImportModel'

function action(name: string, type = 'GET'): ScriptActionDefinition {
  return { name, type, target: `/${name.toLowerCase()}`, headers: {}, body: '' }
}

describe('script editor import model', () => {
  it('accepts source-review arrays and rejects unrelated preserved objects', () => {
    const review = { mappings: [] }
    expect(readSourceReview({ preserved: { source_review: review } })).toBe(review)
    expect(readSourceReview({ preserved: { source_review: { summary: 'not a review' } } })).toBeNull()
    expect(readSourceReview({ preserved: { source_review: [] } })).toBeNull()
    expect(readSourceReview(undefined)).toBeNull()
  })

  it('reads imported VM parameters from the normalized preserved java_vm_settings object', () => {
    expect(
      readImportedJavaVMParameters({
        preserved: { java_vm_settings: { additional_vm_parameters: ['-Xmx512m', '-Denv=perf'] } },
      }),
    ).toEqual(['-Xmx512m', '-Denv=perf'])
  })

  it('falls back to tokenizing the raw JavaVM section from runtime_files for older imports', () => {
    expect(
      readImportedJavaVMParameters({
        preserved: {
          runtime_files: {
            'default.cfg': { 'JavaVM:Options': { Java_VM_Params: '-Xmx256m -Dlabel=perf' } },
          },
        },
      }),
    ).toEqual(['-Xmx256m', '-Dlabel=perf'])
  })

  it('keeps quoted VM arguments intact in the legacy fallback tokenizer', () => {
    expect(
      readImportedJavaVMParameters({
        preserved: {
          runtime_files: {
            'default.cfg': { JavaVM: { VmParams: '-Xmx256m -Dlabel="hello world" -Dpath="/opt/app dir"' } },
          },
        },
      }),
    ).toEqual(['-Xmx256m', '-Dlabel=hello world', '-Dpath=/opt/app dir'])
  })

  it('returns an empty list when no Java VM parameters are present', () => {
    expect(readImportedJavaVMParameters(undefined)).toEqual([])
    expect(readImportedJavaVMParameters({ preserved: { runtime_files: { 'default.cfg': { HTTP: { KeepAlive: '1' } } } } })).toEqual([])
  })

  it('selects the most specific mapping for an action and supports name fallback', () => {
    const checkout = {
      ...action('Checkout'),
      metadata: { source_transaction: 'purchase' },
    }
    const review: SourceArchiveReview = {
      mappings: [
        { id: 'nested', source_file: 'Action.c', start_line: 1, target_path: 'actions[0].params.requests[0]', status: 'review' },
        { id: 'exact', source_file: 'Action.c', start_line: 1000, target_path: 'actions[0]', status: 'review' },
        { id: 'transaction', source_file: 'Action.c', start_line: 3, target_name: 'PURCHASE', status: 'review' },
      ],
    }

    expect(findSourceMappingForAction(review, checkout, 0)?.id).toBe('exact')
    expect(findSourceMappingForAction({ mappings: [review.mappings![2]] }, checkout, 0)?.id).toBe('transaction')
    expect(findSourceMappingForAction(review, checkout, -1)).toBeNull()
    expect(findSourceMappingForAction(review, undefined, 0)).toBeNull()
  })

  it('normalizes TrueClient promotion evidence with safe defaults and bounded counts', () => {
    const metadata: ScriptImportMetadata = {
      source: 'truclient',
      source_script_name: 'Checkout',
      preserved: {
        trueclient2_promotion_review: {
          status: ' replay_evidence_attached ',
          compatibility: {
            promotion_allowed: 'yes',
            selector_confidence_pct: 97.8,
            frame_window_blockers: -2,
          },
          gates: {
            replay_required: '1',
            review_required_actions: 2.9,
            replay_warnings: [' warning ', '', 42],
          },
          replay_evidence: {
            events: 4.7,
            failed: Number.NaN,
          },
          next_actions: [' Replay script ', ''],
        },
      },
    }

    const review = readTrueClientPromotionReview(metadata)
    expect(review).not.toBeNull()
    expect(review?.status).toBe('replay_evidence_attached')
    expect(review?.source).toBe('truclient')
    expect(review?.sourceScriptName).toBe('Checkout')
    expect(review?.compatibility).toMatchObject({
      promotionAllowed: true,
      selectorConfidencePct: 97,
      frameWindowBlockers: 0,
    })
    expect(review?.gates.reviewRequiredActions).toBe(2)
    expect(review?.gates.replayWarnings).toEqual(['warning'])
    expect(review?.replayEvidence).toMatchObject({ status: 'not_run', events: 4, failed: 0 })
    expect(review?.nextActions).toEqual(['Replay script'])
  })

  it('formats promotion statuses and singular/plural counts', () => {
    expect(formatTrueClientPromotionStatus('promotion_ready')).toBe('Promotion ready')
    expect(formatTrueClientPromotionStatus('custom_review_state')).toBe('Custom Review State')
    expect(formatPromotionCount(1, 'event')).toBe('1 event')
    expect(formatPromotionCount(2, 'person', 'people')).toBe('2 people')
  })

  it('builds object-descriptor rows only from reviewable imported steps', () => {
    const script: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      protocol: 'browser',
      actions: [
        { ...action('Open', 'browser_navigate'), selector: '#current' },
        action('API'),
        { ...action('Click', 'browser_click'), selector: '.submit' },
      ],
    }
    const metadata: ScriptImportMetadata = {
      preserved: {
        trueclient_archive_inspection: {
          object_repositories: [{ id: 'repo-1' }],
          unsupported_fragments: [{ id: 'unsupported-1' }],
          steps: [
            {
              step_id: 'open',
              action_name: 'Open page',
              object_descriptor_id: 'object-1',
              status: 'ready',
              selector_candidates: [
                { kind: 'css', value: ' #next ', confidence: 0.9, reason: 'stable id' },
                { kind: 'css', value: '' },
              ],
              replay_diagnostics: [{ summary: 'Found during replay' }, { code: 'fallback' }, null],
            },
            { step_id: 'api', object_descriptor_id: 'object-2', selector_candidates: [] },
            { step_id: 'empty', selector_candidates: [{ value: '' }] },
          ],
        },
      },
    }

    const review = buildWeb2ObjectDescriptorReview(script, metadata)
    expect(review).toMatchObject({ repositoryCount: 1, candidateCount: 1, unsupportedCount: 1 })
    expect(review.rows).toHaveLength(2)
    expect(review.rows[0]).toMatchObject({
      label: 'Open page',
      descriptorId: 'object-1',
      actionIndex: 0,
      currentSelector: '#current',
      replayDiagnostics: ['Found during replay', 'fallback'],
      candidates: [{ kind: 'css', value: '#next', confidence: 0.9, reason: 'stable id' }],
    })
    expect(review.rows[1].actionIndex).toBeNull()
  })

  it('finds actions and imported locations with exact-first, case-insensitive fallback', () => {
    const actions = [action('Login'), action('Checkout')]
    expect(findActionIndexByName(actions, 'Checkout')).toBe(1)
    expect(findActionIndexByName(actions, ' login ')).toBe(0)
    expect(findActionIndexByName(actions, 'missing')).toBeNull()
    expect(findActionIndexByImportedLocation(actions, 'Request 2')).toBe(1)
    expect(findActionIndexByImportedLocation(actions, 'Step 0')).toBeNull()
    expect(findActionIndexByImportedLocation(actions, 'Request 3')).toBeNull()
    expect(formatImportedLocationLabel(actions, 'Request 2', 1)).toBe('Request 2: Checkout')
    expect(formatImportedLocationLabel(actions, '', null)).toBe('Unknown action')
  })

  it('finds parameter data sources across import naming conventions', () => {
    const dataSources = [
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true },
      { name: 'Orders', type: 'csv', strategy: 'sequential', first_row_header: true },
    ]
    const parameters = [
      { name: 'user', type: 'file', data_source: 'USERS' },
      { name: 'order', type: 'file', data_source: 'Orders' },
    ]

    expect(findDataSourceIndexByName(dataSources, ' orders ')).toBe(1)
    expect(findFirstParameterIndexByDataSource(parameters, 'users')).toBe(0)
    expect(findImportedParameterMappingDataSourceIndex(dataSources, { Table: 'C:\\Data Files\\Users.csv' })).toBe(0)
    expect(findImportedParameterMappingDataSourceIndex(dataSources, { ignored: 'users.csv' })).toBeNull()
    expect(normalizeParameterDataLookup(' USERS ')).toBe('users')
  })

  it.each([
    ['Think Time', 'think'],
    ['run logic', 'runlogic'],
    ['Web HTTP/HTML', 'web_runtime'],
    ['SOAP Settings', 'soap'],
    ['Java over HTTP', 'java_http'],
    ['Java VM', 'java_vuser'],
    ['Java Environment Settings', 'java_vuser'],
    ['database runtime', 'database'],
    ['Network Runtime', 'network'],
    ['unknown', null],
  ] as const)('maps imported runtime area %s to %s', (area, expected) => {
    expect(getImportedRuntimeSectionId(area)).toBe(expected)
  })

  it('normalizes the complete import summary and parameter-file mappings', () => {
    const metadata: ScriptImportMetadata = {
      preserved: {
        runtime_files: { 'default.cfg': {} },
        parameter_files: [' Users.prm ', '', 42],
        parameter_file_sections: {
          'Users.prm': {
            Login: { Table: 'users.csv', ColumnName: ' username ', Empty: '' },
          },
        },
        project_settings: { scheduler: {} },
        unsupported_functions: [' web_reg_save_param ', 3],
        correlation_suggestions: [{
          name: ' token ',
          source: 'body',
          expression: '$.token',
          found_at: 'Request 1',
          used_at: [' Request 2 ', ''],
        }],
        runtime_settings_parity: [{
          id: ' timeout ',
          area: ' HTTP ',
          concept: ' timeout ',
          status: ' partial ',
          runtime_files: [' default.cfg '],
        }, {
          id: ' runtime_non_applicable ',
          area: ' Runtime Settings ',
          concept: ' inert ',
          status: ' non_applicable ',
          runtime_files: [' default.cfg '],
        }],
        runtime_settings_status_counts: { partial: 1, non_applicable: 1, ignored: '2' },
        runtime_settings_migration_readiness: {
          score_pct: 80,
          applicable_count: 1,
          excluded_unused_count: 1,
          unsupported_explicit_count: 1,
          summary: ' Ready after review ',
          blocking_settings: [],
        },
      },
    }
    const summary = getImportSummary(metadata)

    expect(summary).toMatchObject({
      runtimeFiles: ['default.cfg'],
      parameterFiles: ['Users.prm'],
      projectSections: ['scheduler'],
      unsupportedFunctions: ['web_reg_save_param'],
      runtimeSettingStatusCounts: { partial: 1, non_applicable: 1 },
      runtimeSettingReadiness: {
        score_pct: 80,
        applicable_count: 1,
        excluded_unused_count: 1,
        unsupported_explicit_count: 1,
        summary: 'Ready after review',
      },
    })
    expect(summary.correlationSuggestions[0]).toMatchObject({ name: 'token', used_at: ['Request 2'] })
    expect(summary.runtimeSettingsParity[0]).toMatchObject({ id: 'timeout', area: 'HTTP', source_state: 'explicit', runtime_files: ['default.cfg'] })
    expect(summary.runtimeSettingsParity[1]).toMatchObject({ id: 'runtime_non_applicable', source_state: 'unset_or_unused' })
    expect(summary.parameterFileSections[0]).toEqual({
      file: 'Users.prm',
      name: 'Login',
      values: { Table: 'users.csv', ColumnName: 'username' },
    })

    const script = { ...EMPTY_SCRIPT, data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', first_row_header: true }] }
    expect(buildImportedParameterFileMappings(script, summary)).toEqual([{
      section: summary.parameterFileSections[0],
      sourceName: 'users',
    }])
  })

  it('builds stable correlation navigation targets for source and use locations', () => {
    const actions = [action('Login'), action('Checkout')]
    const targets = buildImportedCorrelationFocusTargets(actions, [{
      name: 'token',
      source: 'body',
      expression: '$.token',
      found_at: 'Request 1',
      used_at: ['Request 2', 'Request 9'],
    }])

    expect(targets[0]).toMatchObject({
      foundAtActionIndex: 0,
      foundAtLabel: 'Request 1: Login',
      usedAtLocations: [
        { location: 'Request 2', actionIndex: 1, label: 'Request 2: Checkout' },
        { location: 'Request 9', actionIndex: null, label: 'Request 9' },
      ],
      usedAtTargets: [{ location: 'Request 2', actionIndex: 1, label: 'Request 2: Checkout' }],
    })
  })

  it('summarizes imported draft changes without counting case-only named-list changes', () => {
    const baseline: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      actions: [action('Login')],
      parameters: [{ name: 'User', type: 'list', values: ['a'] }],
      data_sources: [{ name: 'Users', type: 'csv', strategy: 'sequential', first_row_header: true }],
    }
    const current: ScriptDefinition = {
      ...baseline,
      actions: [{ ...baseline.actions[0], target: '/v2/login' }],
      parameters: [{ name: 'user', type: 'list', values: ['b'] }],
      data_sources: [{ name: 'users', type: 'csv', strategy: 'random', first_row_header: true }],
    }

    expect(buildImportedDraftDiffSummary(baseline, current)).toMatchObject({
      changed: true,
      actionChanges: 1,
      parameterChanges: 0,
      dataSourceChanges: 0,
    })
    expect(buildImportedDraftDiffSummary(null, current).changed).toBe(false)
  })

  it('refreshes and clears validation-owned runtime metadata without disturbing other import evidence', () => {
    const script: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      metadata: { import: { source: 'archive', preserved: { source_review: { mappings: [] }, runtime_settings_parity: [{ stale: true }] } } },
    }
    const refreshed = applyValidationRuntimeSettingsMetadata(script, {
      runtime_settings_parity: [{ id: 'timeout', area: 'HTTP', concept: 'Timeout', status: 'executed', runtime_files: [] }],
      runtime_settings_status_counts: { executed: 1 },
      migration_readiness: { score_pct: 100, blocked: false, summary: 'Ready', blocking_statuses: [], blocking_settings: [] },
    } as never)

    expect(refreshed.metadata?.import?.preserved).toMatchObject({
      source_review: { mappings: [] },
      runtime_settings_status_counts: { executed: 1 },
      runtime_settings_migration_readiness: { score_pct: 100 },
    })
    expect(refreshed.metadata?.import?.preserved?.runtime_settings_parity).toHaveLength(1)

    const cleared = applyValidationRuntimeSettingsMetadata(refreshed, {} as never)
    expect(cleared.metadata?.import?.preserved).toEqual({ source_review: { mappings: [] } })
    expect(applyValidationRuntimeSettingsMetadata(EMPTY_SCRIPT, {} as never)).toBe(EMPTY_SCRIPT)
  })

  it('carries the import-time status, note and draft-only mark of a parity entry', () => {
    const entry = { id: 'timeout', area: 'HTTP', concept: 'Timeout', status: 'executed', import_status: 'non_applicable', import_notes: 'Dormant in source.', draft_only: false }
    const drafted = { id: 'tls', area: 'TLS', concept: 'Range', status: 'executed', draft_only: true }
    const summary = getImportSummary({ preserved: { runtime_settings_parity: [entry, drafted] } } as unknown as ScriptImportMetadata)
    expect(summary.runtimeSettingsParity).toMatchObject([entry, drafted])
    expect(summary.runtimeSettingsParity[1]).not.toHaveProperty('import_status')
  })

  it('refreshes the archive readiness a settings edit returned and keeps what the response leaves out', () => {
    const section = (key: string, summary: string) => ({ key, title: key, severity: 'warning', summary, items: [] })
    const result = {
      summary: { project_file: 'a.usr', runtime_settings_parity: [{ id: 'old' }], runtime_settings_status_counts: { partial: 1 }, migration_readiness: { score_pct: 50, blocked: true } },
      review_sections: [section('warnings', 'kept'), section('runtime_settings_parity', 'old')],
    } as unknown as Parameters<typeof withRefreshedRuntimeReadiness>[0]
    expect(withRefreshedRuntimeReadiness(result, undefined)).toBe(result)
    expect(withRefreshedRuntimeReadiness(result, {})).toEqual(result)
    const refreshed = withRefreshedRuntimeReadiness(result, {
      runtime_settings_parity: [],
      runtime_settings_status_counts: { executed: 1 },
      migration_readiness: { score_pct: 100, blocked: false },
      review_sections: [section('runtime_settings_parity', 'new'), section('runtime_settings_migration_readiness', 'added'), section('warnings', 'ignored')],
    })
    expect(refreshed.summary).toEqual({ project_file: 'a.usr', runtime_settings_parity: [], runtime_settings_status_counts: { executed: 1 }, migration_readiness: { score_pct: 100, blocked: false } })
    expect(refreshed.review_sections.map(item => [item.key, item.summary])).toEqual([['warnings', 'kept'], ['runtime_settings_parity', 'new'], ['runtime_settings_migration_readiness', 'added']])
  })

  it('formats runtime statuses and preserved parameter mapping details', () => {
    expect(formatRuntimeSettingStatusLabel('compatibility_only')).toBe('Compatibility-only')
    expect(formatRuntimeSettingStatusLabel('custom_status')).toBe('custom status')
    expect(formatImportParameterMapping({ Type: 'Table', ColumnName: 'user', Table: 'users.csv' }))
      .toBe('Table • column user • table users.csv')
    expect(formatImportParameterMapping({})).toBe('No preserved mapping details')
  })
  it.each(['original_import', 'future_domain'])('does not infer current action or correlation navigation from %s paths', domain => {
    const currentActions = [action('Unrelated native action'), action('Another native action')]
    const source = { target_domain: domain, mappings: [{ id: 'old', source_file: 'capture.har', start_line: 1, target_path: 'actions[0]', target_name: 'Unrelated native action', status: 'converted' }] }
    expect(findSourceMappingForAction(source, currentActions[0], 0)).toBeNull()
    const targets = buildImportedCorrelationFocusTargets(currentActions, [{ name: 'value', source: 'body', expression: '$.result', found_at: 'Request 1', used_at: ['Request 2'] }], source)
    expect(targets[0]).toMatchObject({ foundAtActionIndex: null, foundAtLabel: 'Request 1', usedAtTargets: [], usedAtLocations: [{ location: 'Request 2', actionIndex: null, label: 'Request 2' }] })
  })

  it('normalizes legacy native-selected source navigation while leaving generic imports current', () => {
    const review = { mappings: [{ id: 'original', source_file: 'capture.har', target_path: 'actions[0]', target_name: 'Unrelated', status: 'converted' }] }
    const preserved = { source_review: review, salesforce_review: { native_preview: { correlations: [] } } }
    const native = readSourceReview({ source: 'salesforce', preserved })!
    expect(native.target_domain).toBe('original_import')
    expect(findSourceMappingForAction(native, action('Unrelated'), 0)).toBeNull()
    expect(buildImportedCorrelationFocusTargets([action('Unrelated')], [{ name: 'value', source: 'body', expression: '$.value', found_at: 'Request 1', used_at: [] }], native)[0].foundAtActionIndex).toBeNull()
    const generic = readSourceReview({ source: 'har', preserved })!
    expect(generic).toBe(review)
    expect(findSourceMappingForAction(generic, action('Unrelated'), 0)?.id).toBe('original')
    expect(preserved.source_review).toBe(review)
  })

  it('derives parity source_state strictly from status and preserves legacy mapped disposition inheritance', () => {
    const summary = getImportSummary({
      preserved: {
        runtime_settings_parity: [
          {
            id: 'tls',
            area: 'Security',
            concept: 'TLS version',
            status: 'blocked',
            source_state: 'unset_or_unused',
            runtime_files: ['default.cfg'],
          },
          {
            id: 'runtime_error_log_buffer',
            area: 'Logging',
            concept: 'Error buffer',
            status: 'non_applicable',
            runtime_files: ['default.cfg'],
          },
        ],
      },
    })
    expect(summary.runtimeSettingsParity[0].source_state).toBe('explicit')
    expect(summary.runtimeSettingsParity[1].source_state).toBe('unset_or_unused')

    const dispositions = readImportedRuntimeSettingDispositions({
      preserved: {
        runtime_setting_dispositions: {
          'default.cfg': {
            Log: {
              AutoLogBufferSize: { status: 'mapped', parity_id: 'runtime_error_log_buffer' },
            },
            WEB: {
              DisableAED: { status: 'compatibility_only', source_state: 'unset_or_unused' },
              MissingStatusRow: { source_state: 'unset_or_unused' },
            },
          },
        },
      },
    })
    expect(dispositions['default.cfg'].Log.AutoLogBufferSize.source_state).toBeUndefined()
    expect(dispositions['default.cfg'].WEB.DisableAED.source_state).toBeUndefined()
    expect(dispositions['default.cfg'].WEB.MissingStatusRow.source_state).toBeUndefined()

    const groups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'http',
      metadata: {
        import: {
          preserved: {
            runtime_files: {
              'default.cfg': {
                Log: { AutoLogBufferSize: '1', DormantErrorLogAlias: '1' },
                WEB: { DisableAED: '0' },
              },
            },
            runtime_settings_parity: [
              {
                id: 'runtime_error_log_buffer',
                area: 'Logging',
                concept: 'Error buffer',
                fields: ['config.log.error_buffer_bytes'],
                status: 'non_applicable',
                runtime_files: ['default.cfg'],
              },
            ],
            runtime_setting_dispositions: {
              'default.cfg': {
                Log: {
                  AutoLogBufferSize: { status: 'mapped', parity_id: 'runtime_error_log_buffer', fields: ['config.log.error_buffer_bytes'] },
                  DormantErrorLogAlias: { status: 'mapped', parity_id: 'runtime_error_log_buffer' },
                },
                WEB: {
                  DisableAED: { status: 'compatibility_only', source_state: 'unset_or_unused' },
                },
              },
            },
          },
        },
      },
    })
    expect(groups['Not applicable'].map(row => row.path)).toContain('config.log.error_buffer_bytes')
    expect(groups['Not applicable'].map(row => row.label)).toContain('DormantErrorLogAlias')
    expect(groups['Preserved only'].map(row => row.label)).toContain('DisableAED')
    expect(groups['Not applicable'].map(row => row.label)).not.toContain('DisableAED')

    // Promoted dormant parity entries move into their active group once configured on the draft, while unconfigured dormant siblings under active parity stay Not applicable.
    const promotedGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'http',
      config: {
        ...EMPTY_SCRIPT.config,
        log: { level: 'standard', on_error_only: false },
        results: { message_detail: { mode: 'errors', include_resources: true } },
      },
      metadata: {
        import: {
          preserved: {
            runtime_files: {
              'default.cfg': {
                Log: { LogOptions: 'LogBrief', MsgClassData: '1' },
                WEB: { SaveSnapshotResources: '1' },
              },
            },
            runtime_settings_parity: [
              {
                id: 'logging',
                area: 'Logging',
                concept: 'Log level and extended options',
                fields: ['config.log'],
                status: 'executed',
                runtime_files: ['default.cfg'],
              },
              {
                id: 'runtime_snapshot_resources',
                area: 'Diagnostics',
                concept: 'Snapshot resources',
                fields: ['config.results.message_detail.include_resources'],
                status: 'partial',
                notes: 'Resource capture differs from source.',
                runtime_files: ['default.cfg'],
              },
            ],
            runtime_setting_dispositions: {
              'default.cfg': {
                Log: {
                  LogOptions: { status: 'mapped', parity_id: 'logging', fields: ['config.log.level'] },
                  MsgClassData: { status: 'non_applicable', reason: 'unused_mode_value', parity_id: 'logging', fields: ['config.log'] },
                },
                WEB: {
                  SaveSnapshotResources: {
                    status: 'non_applicable',
                    reason: 'disabled_feature',
                    parity_id: 'runtime_snapshot_resources',
                    fields: ['config.results.message_detail.include_resources'],
                  },
                },
              },
            },
          },
        },
      },
    })
    expect(promotedGroups['Requires decision'].map(row => row.path)).toContain('config.results.message_detail.include_resources')
    expect(promotedGroups['Not applicable'].map(row => row.label)).not.toContain('SaveSnapshotResources')
    expect(promotedGroups['Not applicable'].map(row => row.label)).toContain('MsgClassData')

    // Per-field aliases, extended_options parent-log gating, false boolean suffixes, inactive parent gates, and empty-fields parity rows stay accurate.
    const granularGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'http',
      config: {
        ...EMPTY_SCRIPT.config,
        log: { level: 'standard', on_error_only: true, error_buffer_bytes: 65536, extended_options: ['parameter_substitution', 'data_returned', 'advanced_trace'] },
        browser_emulation: { mode: 'specific', browser_type: 'chrome' },
        results: { message_detail: { mode: 'errors', include_resources: false } },
      },
      metadata: {
        import: {
          preserved: {
            runtime_files: {
              'default.cfg': {
                Log: { MsgClassParameters: '1', MsgClassData: '1', MsgClassFull: '1', AutoLogBufferSize: '64' },
                'Browser Emulation': { BrowserType: 'Chrome', BrowserVersion: '99', BrowserPlatform: 'Windows' },
                WEB: { SaveSnapshotResources: '0', MysteryDormant: '1' },
              },
            },
            runtime_settings_parity: [
              { id: 'logging', area: 'Logging', concept: 'Logging', fields: ['config.log'], status: 'executed', runtime_files: ['default.cfg'] },
              { id: 'runtime_error_log_buffer', area: 'Logging', concept: 'Error buffer', fields: ['config.log.error_buffer_bytes'], status: 'executed', runtime_files: ['default.cfg'] },
              {
                id: 'browser_selection',
                area: 'Browser Emulation',
                concept: 'Specific browser selection',
                fields: ['config.browser_emulation.browser_type', 'config.browser_emulation.browser_version', 'config.browser_emulation.platform'],
                status: 'executed',
                runtime_files: ['default.cfg'],
              },
              { id: 'runtime_snapshot_resources', area: 'Diagnostics', concept: 'Snapshot resources', fields: ['config.results.message_detail.include_resources'], status: 'executed', runtime_files: ['default.cfg'] },
              { id: 'pathless_promoted', area: 'HTTP', concept: 'Pathless', fields: [], status: 'partial', runtime_files: ['default.cfg'] },
            ],
            runtime_setting_dispositions: {
              'default.cfg': {
                Log: {
                  MsgClassParameters: { status: 'non_applicable', reason: 'unused_mode_value', parity_id: 'logging', fields: ['config.log'] },
                  MsgClassData: { status: 'non_applicable', reason: 'unused_mode_value', parity_id: 'logging', fields: ['config.log'] },
                  MsgClassFull: { status: 'non_applicable', reason: 'unused_mode_value', parity_id: 'logging', fields: ['config.log'] },
                  AutoLogBufferSize: { status: 'non_applicable', reason: 'disabled_feature', parity_id: 'runtime_error_log_buffer', fields: ['config.log.error_buffer_bytes'] },
                },
                'Browser Emulation': {
                  BrowserType: { status: 'non_applicable', reason: 'superseded_setting', parity_id: 'browser_selection', fields: ['config.browser_emulation.browser_type', 'config.browser_emulation.browser_version', 'config.browser_emulation.platform'] },
                  BrowserVersion: { status: 'non_applicable', reason: 'superseded_setting', parity_id: 'browser_selection', fields: ['config.browser_emulation.browser_type', 'config.browser_emulation.browser_version', 'config.browser_emulation.platform'] },
                  BrowserPlatform: { status: 'non_applicable', reason: 'superseded_setting', parity_id: 'browser_selection', fields: ['config.browser_emulation.browser_type', 'config.browser_emulation.browser_version', 'config.browser_emulation.platform'] },
                },
                WEB: {
                  SaveSnapshotResources: { status: 'non_applicable', reason: 'disabled_feature', parity_id: 'runtime_snapshot_resources', fields: ['config.results.message_detail.include_resources'] },
                  MysteryDormant: { status: 'non_applicable', reason: 'disabled_feature', parity_id: 'pathless_promoted' },
                },
              },
            },
          },
        },
      },
    })
    // Under level='standard' + on_error_only=true, parameter_substitution and advanced_trace run across all buffered actions, while data_returned runs on errors.
    const extRow = granularGroups['Mapped for replay'].find(row => row.path === 'config.log.extended_options')
    expect(extRow?.imported).toContain('MsgClassParameters: 1 (default.cfg / Log) — dormant in source, active in draft')
    expect(extRow?.imported).toContain('MsgClassFull: 1 (default.cfg / Log) — dormant in source, active in draft')
    expect(extRow?.imported).toContain('MsgClassData: 1 (default.cfg / Log) — dormant in source, active on errors in draft')
    expect(granularGroups['Not applicable'].map(row => row.label)).not.toContain('MsgClassData')
    // BrowserType promotes alone; unconfigured BrowserVersion and BrowserPlatform stay Not applicable.
    const browserTypeRow = granularGroups['Mapped for replay'].find(row => row.path === 'config.browser_emulation.browser_type')
    expect(browserTypeRow?.imported).toContain('BrowserType: Chrome')
    expect(browserTypeRow?.imported).not.toContain('BrowserVersion')
    expect(browserTypeRow?.imported).not.toContain('BrowserPlatform')
    expect(granularGroups['Not applicable'].map(row => row.label)).toEqual(expect.arrayContaining(['BrowserVersion', 'BrowserPlatform', 'MysteryDormant']))
    // False boolean promoted row says explicitly disabled in draft, never enabled in draft.
    const snapResRow = granularGroups['Mapped for replay'].find(row => row.path === 'config.results.message_detail.include_resources')
    expect(snapResRow?.imported).toContain('explicitly disabled in draft')
    expect(snapResRow?.imported).not.toContain('enabled in draft')

    // Parent log-level gating on extended_options: disabled keeps all extended_options dormant; standard (without on_error_only) reports active on errors in draft; extended reports active in draft for selected options only.
    const logMetadata = {
      import: {
        preserved: {
          runtime_files: {
            'default.cfg': {
              Log: { MsgClassParameters: '1', MsgClassData: '1', MsgClassFull: '1', AutoLogBufferSize: '64' },
            },
          },
          runtime_settings_parity: [
            { id: 'logging', area: 'Logging', concept: 'Logging', fields: ['config.log'], status: 'executed', runtime_files: ['default.cfg'] },
            { id: 'runtime_error_log_buffer', area: 'Logging', concept: 'Error buffer', fields: ['config.log.error_buffer_bytes'], status: 'executed', runtime_files: ['default.cfg'] },
          ],
          runtime_setting_dispositions: {
            'default.cfg': {
              Log: {
                MsgClassParameters: { status: 'non_applicable', reason: 'unused_mode_value', parity_id: 'logging', fields: ['config.log'] },
                MsgClassData: { status: 'non_applicable', reason: 'unused_mode_value', parity_id: 'logging', fields: ['config.log'] },
                MsgClassFull: { status: 'non_applicable', reason: 'unused_mode_value', parity_id: 'logging', fields: ['config.log'] },
                AutoLogBufferSize: { status: 'non_applicable', reason: 'disabled_feature', parity_id: 'runtime_error_log_buffer', fields: ['config.log.error_buffer_bytes'] },
              },
            },
          },
        },
      },
    }
    const disabledLogGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'http',
      config: { ...EMPTY_SCRIPT.config, log: { level: 'disabled', on_error_only: true, error_buffer_bytes: 65536, extended_options: ['parameter_substitution', 'data_returned', 'advanced_trace'] } },
      metadata: logMetadata,
    })
    // Under exact level='disabled' + on_error_only=true on HTTP, makeLogger silences parameter_substitution/data_returned/error_buffer_bytes, while config.go enables ReplayNetworkTraceConfigKey for advanced_trace.
    expect(disabledLogGroups['Not applicable'].map(row => row.label)).toEqual(
      expect.arrayContaining(['MsgClassParameters', 'MsgClassData', 'AutoLogBufferSize']),
    )
    const disabledHttpTraceRow = disabledLogGroups['Mapped for replay'].find(row => row.path === 'config.log.extended_options')
    expect(disabledHttpTraceRow?.imported).toContain('MsgClassFull: 1 (default.cfg / Log) — dormant in source, active in draft')

    const disabledNoErrLogGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'http',
      config: { ...EMPTY_SCRIPT.config, log: { level: 'disabled', on_error_only: false, error_buffer_bytes: 65536, extended_options: ['parameter_substitution', 'data_returned', 'advanced_trace'] } },
      metadata: logMetadata,
    })
    expect(disabledNoErrLogGroups['Not applicable'].map(row => row.label)).toEqual(
      expect.arrayContaining(['MsgClassParameters', 'MsgClassData', 'MsgClassFull', 'AutoLogBufferSize']),
    )

    const standardNoErrGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'http',
      config: { ...EMPTY_SCRIPT.config, log: { level: 'standard', on_error_only: false, extended_options: ['parameter_substitution', 'data_returned', 'advanced_trace'] } },
      metadata: logMetadata,
    })
    const standardNoErrRow = standardNoErrGroups['Mapped for replay'].find(row => row.path === 'config.log.extended_options')
    expect(standardNoErrRow?.imported).toContain('MsgClassParameters: 1 (default.cfg / Log) — dormant in source, active on sequence/replay errors in draft')
    expect(standardNoErrRow?.imported).toContain('MsgClassData: 1 (default.cfg / Log) — dormant in source, active on sequence/replay errors in draft')
    expect(standardNoErrRow?.imported).toContain('MsgClassFull: 1 (default.cfg / Log) — dormant in source, active on sequence/replay errors in draft')

    // Non-canonical log.level strings match the Go engine's exact switch/comparison behavior (including error_buffer_bytes and HTTP advanced_trace).
    const uppercaseDisabledLogGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'http',
      config: { ...EMPTY_SCRIPT.config, log: { level: 'DISABLED', on_error_only: true, error_buffer_bytes: 65536, extended_options: ['parameter_substitution'] } },
      metadata: logMetadata,
    })
    const uppercaseDisabledRow = uppercaseDisabledLogGroups['Mapped for replay'].find(row => row.path === 'config.log.extended_options')
    expect(uppercaseDisabledRow?.imported).toContain('MsgClassParameters: 1 (default.cfg / Log) — dormant in source, active in draft')
    const uppercaseDisabledBufRow = uppercaseDisabledLogGroups['Mapped for replay'].find(row => row.path === 'config.log.error_buffer_bytes')
    expect(uppercaseDisabledBufRow?.imported).toContain('AutoLogBufferSize: 64')

    const paddedExtendedNoErrGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'http',
      config: { ...EMPTY_SCRIPT.config, log: { level: ' extended ', on_error_only: false, extended_options: ['parameter_substitution', 'data_returned', 'advanced_trace'] } },
      metadata: logMetadata,
    })
    const paddedExtendedRow = paddedExtendedNoErrGroups['Mapped for replay'].find(row => row.path === 'config.log.extended_options')
    expect(paddedExtendedRow?.imported).toContain('MsgClassParameters: 1 (default.cfg / Log) — dormant in source, active on sequence/replay errors in draft')
    expect(paddedExtendedRow?.imported).toContain('MsgClassData: 1 (default.cfg / Log) — dormant in source, active in draft')
    expect(paddedExtendedRow?.imported).toContain('MsgClassFull: 1 (default.cfg / Log) — dormant in source, active in draft')

    const extendedLogGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'http',
      config: { ...EMPTY_SCRIPT.config, log: { level: 'extended', on_error_only: false, extended_options: ['data_returned'] } },
      metadata: logMetadata,
    })
    const extendedRow = extendedLogGroups['Mapped for replay'].find(row => row.path === 'config.log.extended_options')
    expect(extendedRow?.imported).toContain('MsgClassData: 1 (default.cfg / Log) — dormant in source, active in draft')
    expect(extendedRow?.imported).not.toContain('MsgClassParameters')
    expect(extendedLogGroups['Not applicable'].map(row => row.label)).toEqual(
      expect.arrayContaining(['MsgClassParameters', 'MsgClassFull']),
    )

    // download_non_html_resources alias matches SearchForImages on multi-field dispositions, and non-catalog browser_type, inactive browser_emulation modes, or browser-ignored browser_emulation.cache.* fields prevent false promotion.
    const multiFieldDownloadGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'http',
      config: {
        ...EMPTY_SCRIPT.config,
        browser_emulation: {
          mode: 'specific',
          browser_type: 'netscape',
          cache: { simulate_cache: true, download_non_html_resources: true },
        },
      },
      metadata: {
        import: {
          preserved: {
            runtime_files: {
              'default.cfg': {
                'Browser Emulation': { BrowserType: 'Netscape', SearchForImages: '1' },
              },
            },
            runtime_settings_parity: [
              { id: 'browser_selection', area: 'Browser Emulation', concept: 'Specific browser selection', fields: ['config.browser_emulation.browser_type'], status: 'executed', runtime_files: ['default.cfg'] },
              { id: 'download_non_html_resources', area: 'Browser Emulation', concept: 'Download non-HTML resources', fields: ['config.browser_emulation.cache.simulate_cache', 'config.browser_emulation.cache.download_non_html_resources'], status: 'executed', runtime_files: ['default.cfg'] },
            ],
            runtime_setting_dispositions: {
              'default.cfg': {
                'Browser Emulation': {
                  BrowserType: { status: 'non_applicable', reason: 'superseded_setting', parity_id: 'browser_selection', fields: ['config.browser_emulation.browser_type'] },
                  SearchForImages: { status: 'mapped', parity_id: 'download_non_html_resources', fields: ['config.browser_emulation.cache.simulate_cache', 'config.browser_emulation.cache.download_non_html_resources'] },
                },
              },
            },
          },
        },
      },
    })
    const downloadNonHtmlRow = multiFieldDownloadGroups['Mapped for replay'].find(
      row => row.path === 'config.browser_emulation.cache.download_non_html_resources',
    )
    expect(downloadNonHtmlRow?.imported).toContain('SearchForImages: 1')
    const simCacheRow = multiFieldDownloadGroups['Mapped for replay'].find(
      row => row.path === 'config.browser_emulation.cache.simulate_cache',
    )
    expect(simCacheRow?.imported || '').not.toContain('SearchForImages')
    expect(multiFieldDownloadGroups['Not applicable'].map(row => row.label)).toContain('BrowserType')

    // On browser protocol, even when browser.cache_enabled is true/unset, HTTP-only browser_emulation.cache.{cache_content_urls,check_newer_versions} never promote.
    const browserEmulationIgnoredGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: 'browser',
      config: {
        ...EMPTY_SCRIPT.config,
        browser: { cache_enabled: true },
        browser_emulation: { mode: 'specific', browser_type: 'chrome', cache: { cache_content_urls: true, check_newer_versions: true } },
      },
      metadata: {
        import: {
          preserved: {
            runtime_files: {
              'default.cfg': {
                'Browser Emulation': { BrowserType: 'Chrome', CacheHtmlPages: '1', CheckNewerVersions: '1' },
              },
            },
            runtime_settings_parity: [
              { id: 'browser_selection', area: 'Browser Emulation', concept: 'Specific browser selection', fields: ['config.browser_emulation.browser_type'], status: 'executed', runtime_files: ['default.cfg'] },
              { id: 'browser_cache_content_urls', area: 'Browser Emulation', concept: 'Cache content URLs', fields: ['config.browser_emulation.cache.cache_content_urls'], status: 'executed', runtime_files: ['default.cfg'] },
              { id: 'browser_check_newer_versions', area: 'Browser Emulation', concept: 'Check newer versions', fields: ['config.browser_emulation.cache.check_newer_versions'], status: 'executed', runtime_files: ['default.cfg'] },
            ],
            runtime_setting_dispositions: {
              'default.cfg': {
                'Browser Emulation': {
                  BrowserType: { status: 'non_applicable', reason: 'protocol_mismatch', parity_id: 'browser_selection', fields: ['config.browser_emulation.browser_type'] },
                  CacheHtmlPages: { status: 'non_applicable', reason: 'disabled_feature', parity_id: 'browser_cache_content_urls', fields: ['config.browser_emulation.cache.cache_content_urls'] },
                  CheckNewerVersions: { status: 'non_applicable', reason: 'disabled_feature', parity_id: 'browser_check_newer_versions', fields: ['config.browser_emulation.cache.check_newer_versions'] },
                },
              },
            },
          },
        },
      },
    })
    expect(browserEmulationIgnoredGroups['Not applicable'].map(row => row.label)).toEqual(
      expect.arrayContaining(['BrowserType', 'CacheHtmlPages', 'CheckNewerVersions']),
    )

    // Padded/uppercase HTTP protocol normalizes cleanly for fail_transaction_on_error_message=false.
    const uppercaseHttpFailTxGroups = runtimeSettingRows({
      ...EMPTY_SCRIPT,
      protocol: ' HTTP ',
      config: {
        ...EMPTY_SCRIPT.config,
        error_handling: { fail_transaction_on_error_message: false },
      },
      metadata: {
        import: {
          preserved: {
            runtime_files: { 'default.cfg': { General: { FailTransOnErrorMsg: '0' } } },
            runtime_settings_parity: [
              { id: 'runtime_fail_error_message', area: 'Error handling', concept: 'Fail open transactions on error message', fields: ['config.error_handling.fail_transaction_on_error_message'], status: 'executed', runtime_files: ['default.cfg'] },
            ],
            runtime_setting_dispositions: {
              'default.cfg': {
                General: {
                  FailTransOnErrorMsg: { status: 'non_applicable', reason: 'disabled_feature', parity_id: 'runtime_fail_error_message', fields: ['config.error_handling.fail_transaction_on_error_message'] },
                },
              },
            },
          },
        },
      },
    })
    const failTxRow = uppercaseHttpFailTxGroups['Mapped for replay'].find(
      row => row.path === 'config.error_handling.fail_transaction_on_error_message',
    )
    expect(failTxRow?.imported).toContain('explicitly disabled in draft')
  })

})
