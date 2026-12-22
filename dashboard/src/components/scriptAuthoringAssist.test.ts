import { afterEach, describe, expect, it } from 'vitest'

import type { ScriptActionDefinition, ScriptDefinition } from '../types/scripts'
import { getCachedDslActionCatalog, setCachedDslActionCatalog } from './dslActionCatalog'
import {
  scriptBaseURLError,
  applyAuthoringComponentToScript,
  applyMigrationAssistantSuggestion,
  applyScriptRepairSuggestion,
  buildMigrationAssistantSuggestions,
  buildProtocolStarterTemplates,
  buildScriptRepairSuggestions,
  collectAuthoringIssues,
  collectSingleActionAuthoringIssues,
  groupIssuesByAction,
  groupIssuesByPhaseAction,
  normalizeImportedActionNames,
} from './scriptAuthoringAssist'
import { buildImportedDraftDiffSummary } from './scriptEditorImportModel'

const importedScript: ScriptDefinition = {
  name: 'Imported Checkout',
  version: '1.0.0',
  protocol: 'http',
  config: {
    base_url: 'https://api.example.test',
    think_time: { type: 'fixed', mean_ms: 0, ignore: true },
    pacing: { type: 'none' },
    run_logic: { auto_transactions: 'none' },
    error_handling: { continue_on_error: false },
    log: { level: 'standard' },
  },
  actions: [
    {
      name: ' Login Request ',
      type: 'POST',
      method: 'POST',
      target: '/login',
      headers: { 'Content-Type': 'application/json' },
      body: '{"username":"{{param.user_name}}","tenant":"{{data.users.tenant}}"}',
      extractors: [{ name: '', source: 'body', type: 'jsonpath', expression: '' }],
      assertions: [],
    },
    {
      name: 'Login Request',
      type: 'GET',
      method: 'GET',
      target: '',
      headers: {},
      body: '',
      extractors: [],
      assertions: [],
    },
  ],
  parameters: [],
  data_sources: [],
  metadata: {
    import: {
      source: 'enterprise_script_archive',
      source_script_name: 'checkout.usr',
      preserved: {},
    },
  },
}

describe('scriptAuthoringAssist', () => {
  it.each(['http', 'http/1.1', 'http/2', 'soap', 'grpc', 'websocket', 'java_http'])('requires a target for %s even when actions have absolute URLs', protocol => {
    const script = { ...importedScript, protocol, config: { ...importedScript.config, base_url: '  ' } }
    expect(collectAuthoringIssues(script).find(issue => issue.id === 'script:base_url')?.severity).toBe('error')
    expect(collectAuthoringIssues({ ...script, config: { ...script.config, base_url: 'https://example.test' } }).some(issue => issue.id === 'script:base_url')).toBe(false)
  })
  it.each(['browser', 'bruno', 'database', 'network', 'jms', 'jms-solace', 'kafka', 'eventhubs', 'sap_gui', 'java_vuser', ''])('permits protocol-owned connection settings for %s', protocol => {
    expect(collectAuthoringIssues({ ...importedScript, protocol, config: { ...importedScript.config, base_url: '' } }).some(issue => issue.id === 'script:base_url')).toBe(false)
  })

  it('collects action-level lint issues for missing references and malformed steps', () => {
    const issues = collectAuthoringIssues(importedScript)
    const grouped = groupIssuesByAction(issues, importedScript.actions.length)

    expect(issues.some((issue) => issue.message.includes('parameter "user_name"'))).toBe(true)
    expect(issues.some((issue) => issue.message.includes('"users" is not a data source of this script. Bind it in a scenario before running.'))).toBe(true)
    expect(issues.some((issue) => issue.message.includes('missing a name or expression'))).toBe(true)
    expect(grouped[1].some((issue) => issue.message.includes('target is required'))).toBe(true)
    expect(grouped[1].some((issue) => issue.message.includes('duplicated'))).toBe(true)
  })

  it('collects init and teardown lint issues with phase metadata', () => {
    const script: ScriptDefinition = {
      ...importedScript,
      init: [
        {
          name: '',
          type: 'GET',
          method: 'GET',
          target: '',
          headers: {},
          body: '{"token":"{{param.setup_token}}"}',
          extractors: [],
          assertions: [],
        },
      ],
      actions: [
        {
          name: 'Browse',
          type: 'GET',
          method: 'GET',
          target: '/browse',
          headers: {},
          body: '',
          extractors: [],
          assertions: [],
        },
      ],
      teardown: [
        {
          name: 'Cleanup',
          type: 'GET',
          method: 'GET',
          target: '/sessions/{{data.cleanup.id}}',
          headers: {},
          body: '',
          extractors: [],
          assertions: [],
        },
      ],
      parameters: [],
      data_sources: [],
    }

    const issues = collectAuthoringIssues(script)
    const grouped = groupIssuesByPhaseAction(issues, script)

    expect(grouped.init[0].some((issue) => issue.phase === 'init' && issue.message === 'Action name is required.')).toBe(true)
    expect(grouped.init[0].some((issue) => issue.phase === 'init' && issue.message.includes('target is required'))).toBe(true)
    expect(grouped.init[0].some((issue) => issue.phase === 'init' && issue.message.includes('parameter "setup_token"'))).toBe(true)
    expect(grouped.teardown[0].some((issue) => issue.phase === 'teardown' && issue.message.includes('"cleanup" is not a data source of this script'))).toBe(true)
    expect(groupIssuesByAction(issues, script.actions.length)[0].some((issue) => issue.phase === 'init' || issue.phase === 'teardown')).toBe(false)
  })

  it('flags duplicate action names across lifecycle phases', () => {
    const script: ScriptDefinition = {
      ...importedScript,
      init: [{ name: 'Login', type: 'GET', method: 'GET', target: '/init' }],
      actions: [{ name: 'login', type: 'GET', method: 'GET', target: '/main' }],
      teardown: [{ name: 'LOGIN', type: 'GET', method: 'GET', target: '/teardown' }],
    } as ScriptDefinition

    const issues = collectAuthoringIssues(script).filter((issue) => issue.message.includes('duplicated'))

    expect(issues.map((issue) => issue.phase).sort()).toEqual(['action', 'init', 'teardown'])
  })

  it('does not flag backend-deduped action names as duplicates', () => {
    // Importers now emit case-insensitively-unique names (e.g. an Aura
    // token-refresh sequence becomes c_AuraToken_URL / _2 / _3), which must NOT
    // trip the duplicate-name warning.
    const script: ScriptDefinition = {
      ...importedScript,
      actions: ['c_AuraToken_URL', 'c_AuraToken_URL_2', 'c_AuraToken_URL_3'].map((name) => ({
        name,
        type: 'GET',
        method: 'GET',
        target: '/aura',
        headers: {},
        body: '',
        extractors: [],
        assertions: [],
      })),
    }

    const issues = collectAuthoringIssues(script)
    expect(issues.some((issue) => issue.message.includes('duplicated'))).toBe(false)
  })

  describe('target-required validation with the DSL catalog not yet loaded', () => {
    const previousCatalog = getCachedDslActionCatalog()
    afterEach(() => {
      setCachedDslActionCatalog(previousCatalog)
    })

    // Reproduces the import-time false positive: the catalog fetch is async, so
    // the first validation pass runs with cachedCatalog === null and the legacy
    // heuristic governs. Target-less importer types must NOT be flagged.
    it('does not flag target-less imported action types as missing a target', () => {
      setCachedDslActionCatalog(null)
      const script: ScriptDefinition = {
        ...importedScript,
        actions: [
          { name: '99999', type: 'custom_call', target: '', headers: {}, body: '', extractors: [], assertions: [], params: { function: 'web_set_max_html_param_len' } },
          { name: 'T01_LaunchSFApp', type: 'http_sequence', target: '', headers: {}, body: '', extractors: [], assertions: [], params: { requests: [{ name: 'a', type: 'GET', target: '/x' }] } },
          { name: 'T02_Marker', type: 'source_transaction', target: '', headers: {}, body: '', extractors: [], assertions: [] },
        ],
      }
      const issues = collectAuthoringIssues(script)
      expect(issues.some((issue) => issue.message.includes('target is required'))).toBe(false)
    })

    it('still flags HTTP-method actions with an empty target', () => {
      setCachedDslActionCatalog(null)
      const script: ScriptDefinition = {
        ...importedScript,
        actions: [
          { name: 'orphan_get', type: 'GET', method: 'GET', target: '', headers: {}, body: '', extractors: [], assertions: [] },
        ],
      }
      const issues = collectAuthoringIssues(script)
      expect(issues.some((issue) => issue.message.includes('target is required'))).toBe(true)
    })
  })

  it('still flags genuine case-insensitive collisions as duplicates', () => {
    // The dashboard folds case (normalizeTokenName); names differing only by
    // case are real collisions the backend must resolve.
    const script: ScriptDefinition = {
      ...importedScript,
      actions: ['c_AuraToken_URL', 'c_AuraToken_url'].map((name) => ({
        name,
        type: 'GET',
        method: 'GET',
        target: '/aura',
        headers: {},
        body: '',
        extractors: [],
        assertions: [],
      })),
    }

    const issues = collectAuthoringIssues(script)
    expect(issues.some((issue) => issue.message.includes('duplicated'))).toBe(true)
  })

  it('builds protocol starter blocks for browser and HTTP drafts', () => {
    const browserTemplates = buildProtocolStarterTemplates('browser', 2)
    const httpTemplates = buildProtocolStarterTemplates('http', 0)
    const databaseTemplates = buildProtocolStarterTemplates('database', 0)
    const networkTemplates = buildProtocolStarterTemplates('network', 0)

    expect(browserTemplates.map((template) => template.label)).toContain('Navigate')
    expect(browserTemplates.some((template) => template.action.type === 'browser_fill')).toBe(true)
    expect(httpTemplates.some((template) => template.action.type === 'POST')).toBe(true)
    expect(databaseTemplates.some((template) => template.action.type === 'db_query')).toBe(true)
    expect(networkTemplates.some((template) => template.action.type === 'dns_query')).toBe(true)
    expect(buildProtocolStarterTemplates('kafka', 0).map(t => t.action.type)).toEqual(['kafka_produce', 'kafka_consume', 'kafka_request_reply'])
    expect(buildProtocolStarterTemplates('eventhubs', 0).map(t => t.action.type)).toEqual(['eventhubs_produce', 'eventhubs_consume'])
    expect(buildProtocolStarterTemplates('appium', 0).map(t => t.action.type)).toEqual(['appium_tap', 'appium_type', 'appium_wait'])
    expect(buildProtocolStarterTemplates('java_vuser', 0).map(t => t.action.type)).toEqual(['java_vuser_run'])
    expect(buildProtocolStarterTemplates('sap_gui', 0)).toEqual([])
    expect(buildProtocolStarterTemplates('unknown_future_protocol', 0)).toEqual([])
    expect(buildProtocolStarterTemplates('https', 0).some(t => t.action.type === 'POST')).toBe(true)
    expect(buildProtocolStarterTemplates('web', 0).some(t => t.action.type === 'POST')).toBe(true)
    expect(buildProtocolStarterTemplates('web_http', 0).some(t => t.action.type === 'POST')).toBe(true)
  })

  it('does not require explicit targets for transaction and health native actions', () => {
    const script: ScriptDefinition = {
      ...importedScript,
      protocol: 'database',
      actions: [
        { name: 'Begin', type: 'db_begin', target: '', headers: {}, body: '' },
        { name: 'Health', type: 'network_health', target: '', headers: {}, body: '' },
      ],
    }

    const issues = collectAuthoringIssues(script)

    expect(issues.some(issue => issue.message.includes('target is required'))).toBe(false)
  })

  it('normalizes imported action names and applies migration suggestions', () => {
    const normalized = normalizeImportedActionNames(importedScript)
    const suggestionKeys = buildMigrationAssistantSuggestions(importedScript).map((suggestion) => suggestion.key)
    const pacingResult = applyMigrationAssistantSuggestion(importedScript, 'apply_gentle_pacing')

    expect(normalized.script.actions[0].name).toBe('Login_Request')
    expect(normalized.script.actions[1].name).toBe('Login_Request_2')
    expect(suggestionKeys).toContain('normalize_action_names')
    expect(suggestionKeys).toContain('normalize_think_time')
    expect(pacingResult.script.config.pacing?.type).toBe('fixed_delay')
    expect(pacingResult.script.config.pacing?.delay_ms).toBe(1000)
    expect(pacingResult.summary).toBe('Applied fixed-delay pacing at 1 second per iteration.')
  })

  it('does not normalize recorded think time or clear NOTHINK policy controls', () => {
    const recorded: ScriptDefinition = {
      ...importedScript,
      config: {
        ...importedScript.config,
        think_time: {
          type: 'recorded',
          multiplier: 2,
          limit_ms: 5000,
          ignore: true,
        },
      },
    }

    const suggestionKeys = buildMigrationAssistantSuggestions(recorded).map((suggestion) => suggestion.key)
    const defensiveResult = applyMigrationAssistantSuggestion(recorded, 'normalize_think_time')

    expect(suggestionKeys).not.toContain('normalize_think_time')
    expect(defensiveResult.script.config.think_time).toEqual(recorded.config.think_time)
    expect(defensiveResult.script.config.think_time).not.toHaveProperty('mean_ms')
  })

  it('does not reinterpret explicitly disabled think time as a missing default', () => {
    const disabled: ScriptDefinition = {
      ...importedScript,
      config: {
        ...importedScript.config,
        think_time: {
          type: 'none',
          mean_ms: 1000,
          multiplier: 2,
          limit_ms: 5000,
        },
      },
    }

    const suggestionKeys = buildMigrationAssistantSuggestions(disabled).map((suggestion) => suggestion.key)
    const defensiveResult = applyMigrationAssistantSuggestion(disabled, 'normalize_think_time')

    expect(suggestionKeys).not.toContain('normalize_think_time')
    expect(defensiveResult.script.config.think_time).toEqual({
      type: 'none',
      multiplier: 2,
      limit_ms: 5000,
    })
  })

  it('summarizes imported draft deltas against the working draft', () => {
    const currentDraft: ScriptDefinition = {
      ...importedScript,
      config: {
        ...importedScript.config,
        pacing: { type: 'fixed_delay', delay_ms: 1500 },
      },
      actions: [
        {
          ...importedScript.actions[0],
          name: 'Login_Request',
        },
        {
          ...importedScript.actions[1],
          name: 'Fetch_Profile',
          target: '/profile',
        },
        {
          name: 'Submit_Order',
          type: 'POST',
          method: 'POST',
          target: '/orders',
          headers: {},
          body: '',
          extractors: [],
          assertions: [],
        },
      ],
      parameters: [
        {
          name: 'user_name',
          type: 'list',
          update: 'each_iteration',
          values: ['demo'],
        },
      ],
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          path: '',
          strategy: 'sequential',
          delimiter: ',',
          first_row_header: true,
          columns: [],
          inline_data: 'tenant\nperf',
        },
      ],
    }

    const summary = buildImportedDraftDiffSummary(importedScript, currentDraft)

    expect(summary.changed).toBe(true)
    expect(summary.configChanged).toBe(true)
    expect(summary.actionChanges).toBeGreaterThan(0)
    expect(summary.parameterChanges).toBe(1)
    expect(summary.dataSourceChanges).toBe(1)
    expect(summary.details.some((detail) => detail.includes('Action count changed'))).toBe(true)
  })

  it('inserts reusable authoring components into the editable script', () => {
    const result = applyAuthoringComponentToScript(importedScript, {
      id: 'oauth-flow',
      kind: 'auth_flow',
      name: 'OAuth Bearer Token Flow',
      protocols: ['http'],
      summary: 'Acquire a token and reuse it.',
      config: {
        http: {
          default_headers: {
            Authorization: 'Bearer {{var.access_token}}',
          },
        },
      },
      data_sources: [{
        name: 'users',
        type: 'csv',
        path: '',
        strategy: 'unique',
        delimiter: ',',
        first_row_header: true,
        columns: ['username'],
      }],
      parameters: [{
        name: 'username',
        type: 'file',
        data_source: 'users',
        column: 'username',
      }],
      init: [{
        name: 'Acquire Access Token',
        type: 'POST',
        method: 'POST',
        target: '/oauth/token',
        headers: {},
        body: '',
      }],
      actions: [{
        name: 'Lookup Entity',
        type: 'GET',
        method: 'GET',
        target: '/api/entities/{{data.users.entity_id}}',
        headers: {},
        body: '',
      }],
      teardown: [{
        name: 'Logout',
        type: 'POST',
        method: 'POST',
        target: '/logout',
        headers: {},
        body: '',
      }],
    })

    expect(result.summary).toContain('Inserted OAuth Bearer Token Flow')
    expect(result.script.config.http?.default_headers?.Authorization).toBe('Bearer {{var.access_token}}')
    expect(result.script.data_sources?.some(source => source.name === 'users')).toBe(true)
    expect(result.script.parameters?.some(parameter => parameter.name === 'username')).toBe(true)
    expect(result.script.actions.slice(-3).map(action => action.name)).toEqual(['Acquire_Access_Token', 'Lookup_Entity', 'Logout'])
    expect(result.script.actions[result.script.actions.length - 3]?.metadata?.phase).toBe('init')
    expect(result.script.actions[result.script.actions.length - 1]?.metadata?.phase).toBe('teardown')
  })

  it('keeps import provenance on the edited script when a component is inserted', () => {
    const provenance = { source: 'har', source_script_name: 'checkout.har', inputs: { order_id: { mode: 'data' as const, column: 'order_id' } } }
    const result = applyAuthoringComponentToScript({ ...importedScript, metadata: { import: provenance } }, {
      id: 'cart-group',
      kind: 'request_group',
      name: 'Cart Request',
      protocols: ['http'],
      summary: 'Add to cart.',
      actions: [{ name: 'Add To Cart', type: 'POST', method: 'POST', target: '/cart', headers: {}, body: '' }],
    })

    expect(result.summary).toContain('Inserted Cart Request')
    expect(result.script.metadata?.import).toEqual(provenance)
    expect(result.script.actions[result.script.actions.length - 1]?.name).toBe('Add_To_Cart')
  })

  it('splices main actions after the selected action when a target index is supplied', () => {
    const component = {
      id: 'cart-group',
      kind: 'request_group',
      name: 'Cart Request',
      protocols: ['http'],
      summary: 'Add to cart.',
      init: [{ name: 'Warm Up', type: 'GET', method: 'GET', target: '/warm', headers: {}, body: '' }],
      actions: [{ name: 'Add To Cart', type: 'POST', method: 'POST', target: '/cart', headers: {}, body: '' }],
      teardown: [{ name: 'Clear Cart', type: 'POST', method: 'POST', target: '/cart/clear', headers: {}, body: '' }],
    }

    // importedScript has two main actions (indices 0 and 1). Insert after index 0.
    const targeted = applyAuthoringComponentToScript(importedScript, component, 0)
    expect(targeted.script.actions).toHaveLength(5)
    // Main action lands between the two originals; it carries no phase tag.
    expect(targeted.script.actions[1].name).toBe('Add_To_Cart')
    expect(targeted.script.actions[1].metadata?.phase).toBeUndefined()
    // init/teardown stay appended (grouped by phase in the outline regardless of position).
    expect(targeted.script.actions[3].metadata?.phase).toBe('init')
    expect(targeted.script.actions[4].metadata?.phase).toBe('teardown')

    // With no target index the block appends as before (init, main, teardown).
    const appended = applyAuthoringComponentToScript(importedScript, component, null)
    expect(appended.script.actions.slice(-3).map(action => action.name)).toEqual(['Warm_Up', 'Add_To_Cart', 'Clear_Cart'])

    // An out-of-range index falls back to appending.
    const fallback = applyAuthoringComponentToScript(importedScript, component, 99)
    expect(fallback.script.actions.slice(-3).map(action => action.name)).toEqual(['Warm_Up', 'Add_To_Cart', 'Clear_Cart'])
  })

  it('builds and applies sample-backed repair suggestions', () => {
    const repairDraft: ScriptDefinition = {
      ...importedScript,
      actions: [
        {
          name: 'Submit Token',
          type: 'POST',
          method: 'POST',
          target: '/orders/{{data.orders.order_id}}',
          headers: { Authorization: 'Bearer hard-coded-token' },
          body: '{"auth_token":"{{var.dynamic_token}}","session_id":"abc123","password":"top-secret"}',
          extractors: [],
          assertions: [],
        },
        {
          name: 'Click Submit',
          type: 'browser_click',
          target: '',
          selector: 'div:nth-child(2) > button',
          value: '',
        },
      ],
      parameters: [],
      data_sources: [],
    }

    const suggestions = buildScriptRepairSuggestions(repairDraft).map(suggestion => suggestion.key)
    expect(suggestions).toContain('create_missing_data_source')
    expect(suggestions).toContain('parameterize_hard_coded_tokens')
    expect(suggestions).toContain('add_default_assertions')
    expect(suggestions).toContain('stabilize_browser_waits')
    expect(suggestions).toContain('stabilize_browser_selectors')

    const withData = applyScriptRepairSuggestion(repairDraft, 'create_missing_data_source').script
    expect(withData.data_sources?.[0]?.name).toBe('orders')
    expect(withData.data_sources?.[0]?.inline_data).toContain('order_id')

    const withTokens = applyScriptRepairSuggestion(repairDraft, 'parameterize_hard_coded_tokens').script
    expect(withTokens.actions[0].headers?.Authorization).toBe('Bearer {{secret.access_token}}')
    expect(withTokens.actions[0].body).toContain('{{secret.session_id}}')
    expect(withTokens.actions[0].body).toContain('{{secret.password}}')
    expect(withTokens.actions[0].body).toContain('{{var.dynamic_token}}')
    expect(JSON.stringify(withTokens)).not.toContain('hard-coded-token')
    expect(JSON.stringify(withTokens)).not.toContain('abc123')
    expect(JSON.stringify(withTokens)).not.toContain('top-secret')
    expect(withTokens.parameters).toEqual([])

    const withAssertions = applyScriptRepairSuggestion(repairDraft, 'add_default_assertions').script
    expect(withAssertions.actions[0].assertions?.[0]).toEqual({ type: 'status_code', expected: 201 })

    const withBrowserRepairs = applyScriptRepairSuggestion(
      applyScriptRepairSuggestion(repairDraft, 'stabilize_browser_waits').script,
      'stabilize_browser_selectors',
    ).script
    expect(withBrowserRepairs.actions[1].wait_for?.timeout_ms).toBe(10000)
    expect(withBrowserRepairs.actions[1].selector).toBe(repairDraft.actions[1].selector)
    expect(withBrowserRepairs.actions[1].target).toBe(repairDraft.actions[1].target)
    expect(withBrowserRepairs.actions[1].metadata).toEqual(repairDraft.actions[1].metadata)
  })

  it('externalizes every ordered credential header without collapsing duplicates or retaining literals', () => {
    const draft: ScriptDefinition = {
      ...importedScript,
      actions: [{
        name: 'Duplicate credentials',
        type: 'POST',
        method: 'POST',
        target: '/submit',
        headers: {
          authorization: 'Bearer second-secret',
          'X-Api-Key': 'map-only-secret',
        },
        header_list: [
          { name: 'Authorization', value: 'Bearer first-secret' },
          { name: 'authorization', value: 'Bearer second-secret' },
        ],
      }],
      parameters: [],
    }

    const result = applyScriptRepairSuggestion(draft, 'parameterize_hard_coded_tokens').script
    expect(result.actions[0].header_list).toEqual([
      { name: 'Authorization', value: 'Bearer {{secret.access_token}}' },
      { name: 'authorization', value: 'Bearer {{secret.access_token_2}}' },
    ])
    expect(result.actions[0].headers).toEqual({
      authorization: 'Bearer {{secret.access_token_2}}',
      'X-Api-Key': '{{secret.x_api_key}}',
    })
    expect(JSON.stringify(result)).not.toContain('first-secret')
    expect(JSON.stringify(result)).not.toContain('second-secret')
    expect(JSON.stringify(result)).not.toContain('map-only-secret')
  })

  describe('control-flow validation', () => {
    it('flags a control_loop with no count, condition, or for-each source', () => {
      const script: ScriptDefinition = {
        ...importedScript,
        actions: [
          { name: 'Loop', type: 'control_loop', target: '', headers: {}, body: '', extractors: [], assertions: [], control: { steps: [] } },
        ] as unknown as ScriptDefinition['actions'],
      }
      const issues = collectAuthoringIssues(script)
      expect(issues.some((i) => i.actionIndex === 0 && /needs a count, a condition, or a for-each/.test(i.message))).toBe(true)
    })

    it('flags a control_if with neither then-steps nor else-steps', () => {
      const script: ScriptDefinition = {
        ...importedScript,
        actions: [
          { name: 'Branch', type: 'control_if', target: '', headers: {}, body: '', extractors: [], assertions: [], control: {} },
        ] as unknown as ScriptDefinition['actions'],
      }
      const issues = collectAuthoringIssues(script)
      expect(issues.some((i) => i.actionIndex === 0 && /control_if needs then-steps or else-steps/.test(i.message))).toBe(true)
    })

	it('validates control_switch cases and nested branches', () => {
		const script: ScriptDefinition = {
			...importedScript,
			actions: [{
				name: 'Route', type: 'control_switch', target: '',
				control: {
					cases: [
						{ condition: {}, steps: [] },
						{ condition: { expr: 'var.kind == "retry"' }, steps: [{ name: 'Nested', type: 'control_loop', control: { steps: [] } }] },
					],
					default: [],
				},
			}] as unknown as ScriptDefinition['actions'],
		}
		const issues = collectAuthoringIssues(script)
		expect(issues.some(issue => /case 1 needs a condition/.test(issue.message))).toBe(true)
		expect(issues.some(issue => /case 1 needs at least one step/.test(issue.message))).toBe(true)
		expect(issues.some(issue => /Nested → control_loop needs/.test(issue.message))).toBe(true)
	})

    it('flags a for-each control_loop missing its data source', () => {
      const script: ScriptDefinition = {
        ...importedScript,
        actions: [
          { name: 'Loop', type: 'control_loop', target: '', headers: {}, body: '', extractors: [], assertions: [], control: { for_each: { var: 'row' }, steps: [{ name: 's', type: 'GET', target: '/x' }] } },
        ] as unknown as ScriptDefinition['actions'],
      }
      const issues = collectAuthoringIssues(script)
      expect(issues.some((i) => /for-each loop requires a data source/.test(i.message))).toBe(true)
    })

    it('accepts a for-each control_loop with a data source', () => {
      const script: ScriptDefinition = {
        ...importedScript,
        actions: [
          { name: 'Loop', type: 'control_loop', target: '', headers: {}, body: '', extractors: [], assertions: [], control: { for_each: { source: 'users', var: 'row' }, steps: [{ name: 's', type: 'GET', target: '/x' }] } },
        ] as unknown as ScriptDefinition['actions'],
      }
      const issues = collectAuthoringIssues(script)
      expect(issues.some((i) => /control_loop needs|for-each loop requires/.test(i.message))).toBe(false)
    })

    it('flags a malformed control block nested inside a control_if', () => {
      const script: ScriptDefinition = {
        ...importedScript,
        actions: [
          {
            name: 'Outer', type: 'control_if', target: '', headers: {}, body: '', extractors: [], assertions: [],
            control: { condition: { left: '{{var.x}}', op: 'eq', right: '1' }, steps: [{ name: 'InnerLoop', type: 'control_loop', target: '', control: { steps: [] } }] },
          },
        ] as unknown as ScriptDefinition['actions'],
      }
      const issues = collectAuthoringIssues(script)
      expect(issues.some((i) => i.actionIndex === 0 && /InnerLoop → control_loop needs/.test(i.message))).toBe(true)
    })
  })
})

it('locates missing targets on nested requests by their exact branch path', () => {
  const script = { name: 'Nested', version: '1.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'Poll', type: 'control_loop', target: '', control: { count: 2, steps: [{ name: 'Read', type: 'GET', target: '' }] } }] }
  const issue = collectAuthoringIssues(script).find(issue => issue.id.endsWith(':target'))
  expect(issue).toMatchObject({ phase: 'action', actionIndex: 0, stepPath: ['loop[0]'] })
})

describe('scriptBaseURLError', () => {
  const script = (base_url: string, protocol = 'http') => ({ protocol, config: { base_url } }) as Parameters<typeof scriptBaseURLError>[0]
  it('rejects values that cannot reach a target', () => {
    expect(scriptBaseURLError(script('not a url'))).toContain('absolute http(s) URL')
    expect(scriptBaseURLError(script('ftp://files.example.com'))).toContain('absolute http(s) URL')
    expect(scriptBaseURLError(script('shop.example.com'))).toContain('absolute http(s) URL')
  })
  it('accepts absolute, parameterized, relative and non-HTTP values', () => {
    for (const value of ['https://shop.example.com', 'http://127.0.0.1:18189', '{{base_url}}', '/api', '']) expect(scriptBaseURLError(script(value))).toBe('')
    expect(scriptBaseURLError(script('broker:9092', 'kafka'))).toBe('')
  })
})

describe('browser locator authoring validation', () => {
  afterEach(() => setCachedDslActionCatalog(null))

  const issuesFor = (action: Partial<ScriptDefinition['actions'][number]> & { type: string }) => collectAuthoringIssues({
    ...importedScript, protocol: 'browser', parameters: [], data_sources: [],
    actions: [{ target: '', ...action, name: 'Recorded step' }],
  }).filter(issue => issue.severity === 'error')

  it.each(['browser_ws_wait', 'browser_ws_assert', 'browser_back', 'browser_forward',
    'browser_reload', 'browser_scroll', 'browser_wait_response', 'browser_handle_dialog',
    'browser_set_geolocation', 'browser_switch_window', 'browser_press_key'])('does not invent an element locator requirement for %s', type => {
    expect(issuesFor({ type })).toEqual([])
  })

  it('accepts repository bindings and wait conditions while retaining element checks', () => {
    expect(issuesFor({ type: 'browser_click' })).toHaveLength(1)
    expect(issuesFor({ type: 'browser_click', object_ref: 'checkout' })).toEqual([])
    expect(issuesFor({ type: 'browser_click', selector: '#checkout' })).toEqual([])
    expect(issuesFor({ type: 'browser_wait', wait_for: { type: 'network_idle' } })).toEqual([])
    expect(issuesFor({ type: 'browser_wait' })).toHaveLength(1)
    expect(issuesFor({ type: 'browser_wait' })[0].message).toBe('browser_wait needs wait_for, a selector, or a target.')
    expect(issuesFor({ type: 'browser_click' })[0].message).toBe('browser_click needs a selector, target, or object reference.')
    expect(issuesFor({ type: 'browser_navigate', selector: 'https://example.test' })).toEqual([])
    expect(issuesFor({ type: 'browser_navigate' })).toHaveLength(1)
    expect(issuesFor({ type: 'browser_navigate', object_ref: 'not-a-navigation-target' })).toHaveLength(1)
    expect(issuesFor({ type: 'browser_click', object_ref: '   ' })).toHaveLength(1)
  })

  it('uses loaded catalog locator alternatives', () => {
    setCachedDslActionCatalog({ protocols: ['browser'], common_fields: [], actions: [{
      type: 'browser_click', protocols: ['browser'], summary: 'Click',
      require_one_of: [['target', 'selector', 'object_ref']],
    }, { type: 'browser_ws_wait', protocols: ['browser'], summary: 'Wait for a socket' }] })
    expect(issuesFor({ type: 'browser_click' })).toHaveLength(1)
    expect(issuesFor({ type: 'browser_click', object_ref: 'checkout' })).toEqual([])
    expect(issuesFor({ type: 'browser_ws_wait' })).toEqual([])
  })
})


it('checks nested browser locator alternatives without requiring WebSocket targets', () => {
  setCachedDslActionCatalog(null)
  const nested = (action: Partial<ScriptDefinition['actions'][number]> & { type: string }) => collectAuthoringIssues({
    ...importedScript, protocol: 'browser', parameters: [], data_sources: [],
    actions: [{ name: 'Loop', type: 'control_loop', target: '', control: { count: 1, steps: [{ name: 'Nested step', target: '', ...action }] } }],
  }).filter(issue => issue.severity === 'error')
  expect(nested({ type: 'browser_ws_wait' })).toEqual([])
  expect(nested({ type: 'browser_click', object_ref: 'checkout' })).toEqual([])
  expect(nested({ type: 'browser_click' })).toHaveLength(1)
})

it('computes single-action authoring issues with rewritten index/ids and excludes duplicate-name/script checks', () => {
  const multi = {
    ...importedScript,
    config: { ...importedScript.config, base_url: '' },
    parameters: [],
    data_sources: [],
    actions: [
      { name: 'Dup', type: 'GET', target: '/ok' },
      { name: 'Dup', type: 'GET', target: '', params: undefined, body: '{{param.missing}}' },
    ],
    teardown: [{ name: '', type: 'POST', target: '/bye' }],
  } as ScriptDefinition
  const stepOneIssues = collectSingleActionAuthoringIssues(multi, 'action', 1)
  expect(stepOneIssues.map(issue => issue.id)).toEqual(['action:1:target', 'action:1:param:missing'])
  expect(stepOneIssues.every(issue => issue.actionIndex === 1 && issue.phase === 'action')).toBe(true)
  expect(collectSingleActionAuthoringIssues(multi, 'teardown', 0).map(issue => issue.id)).toEqual(['teardown:0:name'])
  expect(collectSingleActionAuthoringIssues(multi, 'action', 99)).toEqual([])
})

it('preserves exact indices, parameter/data checks, and duplicate names across WeakMap-cached large-script mutations', () => {
  const cloneAction = (action: ScriptDefinition['actions'][number]) => JSON.parse(JSON.stringify(action)) as ScriptDefinition['actions'][number]
  const cloneWholeScript = (value: ScriptDefinition) => JSON.parse(JSON.stringify(value)) as ScriptDefinition
  const baseActions: ScriptDefinition['actions'] = Array.from({ length: 150 }, (_, index) => ({
    name: `Step_${index}`,
    type: 'GET',
    target: `/item/${index}?p={{param.shared}}&d={{data.pool.col}}`,
    body: index === 120 ? '{{param.later}} {{data.extra.col}}' : '',
  }))
  const baseScript: ScriptDefinition = {
    ...importedScript,
    config: { ...importedScript.config, base_url: 'https://example.test' },
    parameters: [{ name: 'shared', type: 'csv', data_source: 'pool', column: 'col' }],
    data_sources: [{ name: 'pool', type: 'csv', path: '', strategy: 'sequential', first_row_header: true, columns: ['col'], inline_data: 'col\na' }],
    actions: baseActions,
  }
  const initialIssues = collectAuthoringIssues(baseScript)
  expect(initialIssues.map(issue => issue.id)).toEqual(['action:120:param:later', 'action:120:data:extra'])

  // Insert an action near the front while reusing unchanged action object identities
  const inserted: ScriptDefinition = {
    ...baseScript,
    actions: [
      { name: 'Step_10', type: 'GET', target: '' },
      ...baseActions,
    ],
  }
  expect(collectAuthoringIssues(inserted)).toEqual(collectAuthoringIssues(cloneWholeScript(inserted)))

  // Delete an action, reorder, and add missing parameter / data source
  const reorderedWithBindings: ScriptDefinition = {
    ...baseScript,
    parameters: [
      ...(baseScript.parameters || []),
      { name: 'later', type: 'random_number' },
    ],
    data_sources: [
      ...(baseScript.data_sources || []),
      { name: 'extra', type: 'csv', path: '', strategy: 'sequential', first_row_header: true, columns: ['col'], inline_data: 'col\nb' },
    ],
    actions: [
      baseActions[120],
      ...baseActions.slice(1, 120),
      cloneAction({ ...baseActions[5], name: 'Step_120' }),
    ],
  }
  expect(collectAuthoringIssues(reorderedWithBindings)).toEqual(
    collectAuthoringIssues(cloneWholeScript(reorderedWithBindings)),
  )
})

it('collectIncrementalAuthoringIssues updates active keystroke issues in O(1) while falling back cleanly on structural edits (R-10)', async () => {
  const { collectIncrementalAuthoringIssues } = await import('./scriptAuthoringAssist')
  const baseActions: ScriptActionDefinition[] = Array.from({ length: 150 }, (_, index) => ({
    name: `Step_${index}`,
    type: 'GET',
    target: `/item/${index}`,
  }))
  const baseScript: ScriptDefinition = {
    ...importedScript,
    name: 'Large_Draft',
    config: { ...importedScript.config, base_url: 'https://example.test' },
    parameters: [],
    data_sources: [],
    actions: baseActions,
  }
  const baseIssues = collectAuthoringIssues(baseScript)
  const editedActionScript: ScriptDefinition = {
    ...baseScript,
    actions: baseActions.map((action, index) => (index === 42 ? { ...action, target: '{{param.missing_live}}' } : action)),
  }
  const incremental = collectIncrementalAuthoringIssues(editedActionScript, baseScript, baseIssues)
  expect(incremental).not.toBeNull()
  expect(incremental?.map(issue => issue.id)).toContain('action:42:param:missing_live')

  // Introducing a duplicate action name emits :duplicate-name: immediately before debounce settles.
  const duplicateNameScript: ScriptDefinition = {
    ...baseScript,
    actions: baseActions.map((action, index) => (index === 42 ? { ...action, name: 'Step_10' } : action)),
  }
  const duplicateIncremental = collectIncrementalAuthoringIssues(duplicateNameScript, baseScript, baseIssues)
  expect(duplicateIncremental?.map(issue => issue.id)).toEqual(
    expect.arrayContaining(['action:10:duplicate-name:step_10', 'action:42:duplicate-name:step_10']),
  )

  // Renaming away from an existing duplicate clears :duplicate-name: on both the edited and sibling actions.
  const dedupedScript: ScriptDefinition = {
    ...duplicateNameScript,
    actions: duplicateNameScript.actions.map((action, index) => (index === 42 ? { ...action, name: 'Unique_42' } : action)),
  }
  const dedupedIncremental = collectIncrementalAuthoringIssues(dedupedScript, duplicateNameScript, duplicateIncremental!)
  expect(dedupedIncremental?.some(issue => issue.id.includes(':duplicate-name:'))).toBe(false)

  const insertedActionScript: ScriptDefinition = {
    ...baseScript,
    actions: [{ name: 'Prep', type: 'GET', target: '/prep' }, ...baseActions],
  }
  expect(collectIncrementalAuthoringIssues(insertedActionScript, baseScript, baseIssues)).toBeNull()
})
