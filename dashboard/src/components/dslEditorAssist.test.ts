import { afterEach, describe, expect, it, vi } from 'vitest'

import { CompletionContext } from '@codemirror/autocomplete'
import { json } from '@codemirror/lang-json'
import { ensureSyntaxTree, syntaxTree } from '@codemirror/language'
import { EditorState } from '@codemirror/state'

import { setCachedDslActionCatalog, type DslActionCatalog } from './dslActionCatalog'
import { APEX_DSL_SEMANTIC_MAX_DOC_CHARS } from './apexDslSemanticHighlighting'
import {
  describeTemplateReference,
  diagnosticsFromIssues,
  documentProtocol,
  dslCompletionSource,
  locateJsonPath,
  readScriptReferenceModel,
  templateTokenAt,
} from './dslEditorAssist'

const testCatalog: DslActionCatalog = {
  protocols: ['browser', 'http', 'websocket'],
  common_fields: [
    { name: 'name', required: true, kind: 'string', doc: 'Step name.' },
    { name: 'type', required: true, kind: 'string' },
    { name: 'assertions', kind: 'array' },
  ],
  actions: [
    {
      type: 'browser_click',
      protocols: ['browser'],
      summary: 'Clicks an element.',
      fields: [
        { name: 'selector', kind: 'string', doc: 'Element locator.' },
        { name: 'sync', kind: 'object' },
      ],
    },
    {
      type: 'browser_swipe',
      protocols: ['browser'],
      summary: 'Swipes from an element.',
      fields: [
        { name: 'selector', kind: 'string' },
        { name: 'params.direction', kind: 'enum', enum: ['left', 'right', 'up', 'down'] },
        { name: 'params.distance', kind: 'int' },
      ],
    },
    {
      type: 'ws_connect',
      protocols: ['websocket'],
      summary: 'Opens the connection.',
      fields: [{ name: 'target', required: true, kind: 'string' }],
    },
    {
      type: 'control_if',
      protocols: ['*'],
      summary: 'Conditional block.',
      fields: [{ name: 'control', required: true, kind: 'object' }],
    },
  ],
}

const browserScript = `{
  "name": "demo",
  "protocol": "browser",
  "config": { "base_url": "" },
  "actions": [
    {
      "name": "open",
      "type": "browser_navigate",
      "target": "https://example.com"
    },
    {
      "name": "tap",
      "type": "browser_click",
      "selector": "#go"
    },
    {
      "name": "swipe",
      "type": "browser_swipe",
      "selector": "#list",
      "params": { "direction": "left" }
    }
  ]
}`

function stateFor(doc: string): EditorState {
  const state = EditorState.create({ doc, extensions: [json()] })
  ensureSyntaxTree(state, doc.length, 10_000)
  return state
}

afterEach(() => setCachedDslActionCatalog(null))

const envelopedScript = `{\n  "script": ${browserScript.replace(/\n/g, '\n  ')}\n}`

describe('documentProtocol', () => {
  it('reads the root protocol property', () => {
    expect(documentProtocol(stateFor(browserScript))).toBe('browser')
    expect(documentProtocol(stateFor('{"name":"x"}'))).toBe('')
  })

  it('unwraps the {"script": ...} envelope', () => {
    expect(documentProtocol(stateFor(envelopedScript))).toBe('browser')
  })
})

describe('locateJsonPath', () => {
  it('resolves action indices and nested config paths', () => {
    const state = stateFor(browserScript)
    const action1 = locateJsonPath(state, 'actions[1]')
    expect(action1).not.toBeNull()
    expect(state.sliceDoc(action1!.from, action1!.to)).toContain('"browser_click"')

    const baseUrl = locateJsonPath(state, 'config.base_url')
    expect(baseUrl).not.toBeNull()

    expect(locateJsonPath(state, 'actions[9]')).toBeNull()
    expect(locateJsonPath(state, 'config.missing.deep')).toBeNull()
  })

  it('resolves paths through the {"script": ...} envelope', () => {
    const state = stateFor(envelopedScript)
    const action1 = locateJsonPath(state, 'actions[1]')
    expect(action1).not.toBeNull()
    expect(state.sliceDoc(action1!.from, action1!.to)).toContain('"browser_click"')
  })

  it.each([false, true])('uses a completed owned parse context when the immutable snapshot remains partial (envelope=%s)', wrapped => {
    const script = { protocol: 'browser', actions: Array.from({ length: 1200 }, (_, index) => ({ name: `action-${index}`, type: 'browser_click', selector: '#go' })) }
    const doc = JSON.stringify(wrapped ? { script } : script)
    expect(doc.length).toBeLessThan(APEX_DSL_SEMANTIC_MAX_DOC_CHARS)
    let tick = 0
    const clock = vi.spyOn(Date, 'now').mockImplementation(() => { tick += 1000; return tick })
    let state: EditorState
    try {
      // Force the real initial 20ms parser admission to stop after a slice.
      state = EditorState.create({ doc, extensions: [json()] })
    } finally {
      clock.mockRestore()
    }
    const initial = syntaxTree(state)
    expect(initial.length).toBeLessThan(doc.length)
    const completed = ensureSyntaxTree(state, doc.length, 10_000)
    expect(completed?.length).toBe(doc.length)
    expect(syntaxTree(state)).toBe(initial)
    const range = locateJsonPath(state, 'actions[1199]')
    expect(range).not.toBeNull()
    expect(state.sliceDoc(range!.from, range!.to)).toContain('"action-1199"')
    expect(range!.to).toBeGreaterThan(range!.from)
    expect(documentProtocol(state)).toBe('browser')
  })

  it('refuses optional whole-document path assist above its existing semantic document bound', () => {
    const doc = browserScript + ' '.repeat(APEX_DSL_SEMANTIC_MAX_DOC_CHARS)
    const state = stateFor(doc)
    expect(locateJsonPath(state, 'actions[1]')).toBeNull()
    expect(documentProtocol(state)).toBe('')
  })

  it('refuses array recovery nodes instead of exposing an empty or erroneous action range', () => {
    const state = stateFor('{"script":{"actions":[{},,{}]}}')
    expect(locateJsonPath(state, 'actions[1]')).toBeNull()
  })
})

describe('diagnosticsFromIssues', () => {
  it('maps issue path prefixes to ranges and leaves unmatched issues at the doc start', () => {
    const state = stateFor(browserScript)
    const [located, unmatched] = diagnosticsFromIssues(
      state,
      ['actions[1] "tap": missing target or selector', 'script name is required'],
      'error',
    )
    expect(located.from).toBeGreaterThan(0)
    expect(state.sliceDoc(located.from, located.to)).toContain('"tap"')
    expect(located.severity).toBe('error')
    expect(unmatched.from).toBe(0)
    expect(unmatched.to).toBe(0)
  })
})

function completionAt(doc: string, cursor: string): ReturnType<typeof dslCompletionSource> {
  const pos = doc.indexOf(cursor)
  if (pos < 0) throw new Error(`cursor marker ${cursor} not found`)
  const state = stateFor(doc)
  return dslCompletionSource(new CompletionContext(state, pos + cursor.length, true))
}

describe('dslCompletionSource', () => {
  it('completes action types for the script protocol inside "type" values', () => {
    setCachedDslActionCatalog(testCatalog)
    const result = completionAt(browserScript, '"type": "browser_cl')
    expect(result).not.toBeNull()
    const labels = result!.options.map(option => option.label)
    expect(labels).toContain('browser_click')
    expect(labels).toContain('control_if')
    expect(labels).not.toContain('ws_connect')
  })

	it('recognizes actions nested in a control_switch default branch', () => {
		setCachedDslActionCatalog(testCatalog)
		const source = `{
			"name":"switch", "protocol":"browser", "actions":[{
				"name":"route", "type":"control_switch", "control":{
					"cases":[{"condition":{"expr":"true"},"steps":[{"name":"case","type":"browser_cl"}]}],
					"default":[{"name":"fallback","type":"browser_cl"}]
				}
			}]
		}`
		const result = completionAt(source, '"name":"fallback","type":"browser_cl')
		expect(result?.options.map(option => option.label)).toContain('browser_click')
	})

  it('completes per-type fields and common fields in key position', () => {
    setCachedDslActionCatalog(testCatalog)
    const result = completionAt(browserScript, '"selector": "#go"'.slice(0, 4))
    expect(result).not.toBeNull()
    const labels = result!.options.map(option => option.label)
    expect(labels).toContain('selector')
    expect(labels).toContain('sync')
    expect(labels).toContain('assertions')
  })

  it('completes enum values for params fields', () => {
    setCachedDslActionCatalog(testCatalog)
    const result = completionAt(browserScript, '"direction": "left')
    expect(result).not.toBeNull()
    const labels = result!.options.map(option => option.label)
    expect(labels).toEqual(expect.arrayContaining(['left', 'right', 'up', 'down']))
  })

  it('returns null without a catalog', () => {
    expect(completionAt(browserScript, '"type": "browser_cl')).toBeNull()
  })

  it('completes goal_config keys in PropertyName and bare key positions', () => {
    const doc = `{
      "name": "sla-demo",
      "protocol": "http",
      "goal_config": {
        "trans": []
      },
      "actions": []
    }`
    const propResult = completionAt(doc, '"trans')
    expect(propResult).not.toBeNull()
    expect(propResult!.options.map(option => option.label)).toEqual([
      'transaction_rules',
      'target_average_tps',
      'p95_latency_ms',
      'transaction_response_time_sla_ms',
      'max_error_pct',
      'max_avg_server_processing_ms',
      'max_avg_transfer_ms',
      'max_error_count',
      'min_vusers',
      'max_vusers',
      'stop_on_sla_breach',
      'stop_on_max_errors',
      'sla_breach_window',
    ])

    const bareDoc = `{"name":"sla-demo","protocol":"http","goal_config":{stop},"actions":[]}`
    const bareResult = completionAt(bareDoc, '{stop')
    expect(bareResult).not.toBeNull()
    expect(bareResult!.options.find(option => option.label === 'stop_on_sla_breach')?.apply).toBe('"stop_on_sla_breach": ')
  })

  it('completes goal_config.transaction_rules item keys and enum values (including phase-filtered metrics)', () => {
    const docWithoutPhase = `{
      "name": "sla-demo",
      "protocol": "http",
      "goal_config": {
        "transaction_rules": [
          {
            "transaction": "Checkout",
            "metric": "p95",
            "comparator": "lt",
            "severity": "fa",
            "population": "tr",
            "iterations": "wa",
            "threshold": 250
          }
        ]
      },
      "actions": []
    }`
    const keyResult = completionAt(docWithoutPhase, '"comparator')
    expect(keyResult?.options.map(option => option.label)).toEqual([
      'transaction',
      'phase',
      'metric',
      'comparator',
      'threshold',
      'severity',
      'population',
      'protocol',
      'group',
      'iterations',
    ])

    const allMetrics = completionAt(docWithoutPhase, '"metric": "p95')?.options.map(option => option.label) ?? []
    expect(allMetrics).toContain('p95_duration_ms')
    expect(allMetrics).toContain('error_rate_pct')
    expect(allMetrics).toContain('tps')
    expect(allMetrics).toHaveLength(28)

    expect(completionAt(docWithoutPhase, '"comparator": "lt')?.options.map(option => option.label)).toEqual([
      'lt', 'lte', 'gt', 'gte', 'eq', 'neq',
    ])
    expect(completionAt(docWithoutPhase, '"severity": "fa')?.options.map(option => option.label)).toEqual([
      'fail', 'warning',
    ])
    expect(completionAt(docWithoutPhase, '"population": "tr')?.options.map(option => option.label)).toEqual([
      'transaction', 'action',
    ])
    expect(completionAt(docWithoutPhase, '"iterations": "wa')?.options.map(option => option.label)).toEqual([
      'warm', 'all', 'cold',
    ])

    const docWithPhase = `{
      "script": {
        "name": "sla-demo",
        "protocol": "http",
        "goal_config": {
          "transaction_rules": [
            {
              "transaction": "Checkout",
              "phase": "connect",
              "metric": "p95",
              "comparator": "lte",
              "threshold": 150
            }
          ]
        },
        "actions": []
      }
    }`
    expect(completionAt(docWithPhase, '"phase": "connect')?.options.map(option => option.label)).toEqual([
      'dns', 'connect', 'tls', 'server', 'download',
    ])
    expect(completionAt(docWithPhase, '"metric": "p95')?.options.map(option => option.label)).toEqual([
      'average_duration_ms',
      'min_duration_ms',
      'max_duration_ms',
      'p90_duration_ms',
      'p95_duration_ms',
      'p99_duration_ms',
    ])
  })

  it('completes transaction names discovered from metadata.transaction and source_transaction in the current document', () => {
    const doc = `{
      "name": "tx-discovery",
      "protocol": "http",
      "goal_config": {
        "transaction_rules": [
          { "transaction": "Ch", "metric": "p95_duration_ms", "comparator": "lte", "threshold": 500 }
        ]
      },
      "init": [
        { "name": "Login step", "type": "POST", "target": "/login", "metadata": { "transaction": "Sign In" } }
      ],
      "actions": [
        { "name": "Start Search", "type": "source_transaction", "params": { "function": "lr_start_transaction", "args": ["Catalog Search"] } },
        { "name": "Browse step", "type": "GET", "target": "/items", "metadata": { "source_transaction": "Browse Items" } },
        { "name": "End Search", "type": "source_transaction", "params": { "function": "lr_end_transaction", "args": ["Catalog Search", "LR_AUTO"] } },
        { "name": "Place Order", "type": "source_transaction", "params": { "function": "lr_start_transaction" } }
      ]
    }`
    const result = completionAt(doc, '"transaction": "Ch')
    expect(result).not.toBeNull()
    expect(result!.options.map(option => option.label)).toEqual([
      'Sign In',
      'Catalog Search',
      'Browse Items',
      'Place Order',
    ])
  })
})

const scriptWithRefs = `{
  "name": "demo",
  "protocol": "http",
  "config": { "environment": { "BASE_URL": "https://x" } },
  "parameters": [ { "name": "username", "type": "list" } ],
  "data_sources": [ { "name": "users", "type": "csv", "columns": ["email", "id"] } ],
  "actions": [
    { "name": "login", "type": "GET", "target": "/u/{{param.username}}?e={{data.users.email}}" }
  ]
}`

describe('readScriptReferenceModel', () => {
  it('reads parameters, data sources, and env keys (incl. through the envelope)', () => {
    const model = readScriptReferenceModel(stateFor(scriptWithRefs))
    expect(model.parameters.map(parameter => parameter.name)).toContain('username')
    expect(model.dataSources.map(source => source.name)).toContain('users')
    expect(model.envKeys.has('BASE_URL')).toBe(true)

    const enveloped = `{ "script": ${scriptWithRefs} }`
    expect(readScriptReferenceModel(stateFor(enveloped)).parameters.map(parameter => parameter.name)).toContain('username')
  })

  it('skips the full-document parse for very large imports', () => {
    // Pad a valid script past the size cap so the optional hover assist does not
    // run a multi-MB JSON.parse on every hover. Leading whitespace stays valid
    // JSON, so an empty result proves the cap short-circuited (not a parse error).
    const big = `${' '.repeat(200_001)}${scriptWithRefs}`
    const model = readScriptReferenceModel(stateFor(big))
    expect(model.parameters).toEqual([])
    expect(model.dataSources).toEqual([])
    expect(model.envKeys.size).toBe(0)
  })
})

describe('describeTemplateReference', () => {
  const model = readScriptReferenceModel(stateFor(scriptWithRefs))

  it('marks a defined parameter as known and an undefined one as unknown', () => {
    expect(describeTemplateReference('param.username', model).status).toBe('known')
    const missing = describeTemplateReference('param.nope', model)
    expect(missing.status).toBe('unknown')
    expect(missing.detail).toMatch(/not defined/i)
  })

  it('resolves data bindings and flags a missing column', () => {
    expect(describeTemplateReference('data.users.email', model).status).toBe('known')
    expect(describeTemplateReference('data.users.missing', model).status).toBe('unknown')
    expect(describeTemplateReference('data.absent.email', model).status).toBe('unknown')
  })

  it('flags a missing column of a headered data source', () => {
    const headeredDoc = `{
      "name": "demo",
      "protocol": "http",
      "data_sources": [
        { "name": "users", "type": "csv", "first_row_header": true, "columns": [], "inline_data": "email,name\\na@b.test,A" }
      ],
      "actions": []
    }`
    const headeredModel = readScriptReferenceModel(stateFor(headeredDoc))
    expect(describeTemplateReference('data.users.email', headeredModel).status).toBe('known')
    expect(describeTemplateReference('data.users.missing', headeredModel).status).toBe('unknown')
  })

  it('matches data source names case-insensitively when checking columns', () => {
    const casedDoc = `{
      "name": "demo",
      "protocol": "http",
      "data_sources": [
        { "name": "Users", "type": "csv", "first_row_header": true, "columns": [], "inline_data": "email,name\\na@b.test,A" }
      ],
      "actions": []
    }`
    const casedModel = readScriptReferenceModel(stateFor(casedDoc))
    expect(describeTemplateReference('data.users.email', casedModel).status).toBe('known')
    expect(describeTemplateReference('data.USERS.missing', casedModel).status).toBe('unknown')
  })

  it('checks a linked dataset\'s columns against its data pool as it is now, else its saved list', () => {
    const linkedDoc = `{
      "name": "demo",
      "protocol": "http",
      "data_sources": [
        { "name": "Customers", "type": "data_pool", "pool_id": "pool-1", "pool_name": "Customer accounts", "columns": ["id", "removed"] }
      ],
      "actions": []
    }`
    const linkedModel = readScriptReferenceModel(stateFor(linkedDoc))
    // Saved list while the data pool is loading or unreadable.
    expect(describeTemplateReference('data.customers.removed', linkedModel).status).toBe('known')
    expect(describeTemplateReference('data.customers.newcol', linkedModel).status).toBe('unknown')
    // The data pool's columns now: an added column resolves, a removed one is flagged.
    const now = { customers: { columns: ['id', 'newcol'], poolName: 'Customer accounts' } }
    expect(describeTemplateReference('data.customers.newcol', linkedModel, null, undefined, now).status).toBe('known')
    const removed = describeTemplateReference('data.customers.removed', linkedModel, null, undefined, now)
    expect(removed.status).toBe('unknown')
    expect(removed.detail).toContain('(id, newcol)')
  })

  it('treats runtime/env/secret/fn references as informational, not errors', () => {
    expect(describeTemplateReference('var.csrf', model).status).toBe('info')
    expect(describeTemplateReference('secret.token', model).status).toBe('info')
    expect(describeTemplateReference('env.BASE_URL', model).status).toBe('info')
    expect(describeTemplateReference('fn.uuid()', model).status).toBe('info')
  })

  it('flags an unknown namespace', () => {
    expect(describeTemplateReference('bogus.thing', model).status).toBe('unknown')
  })

  it('attaches a concrete runtime value when one is known, but never for secrets', () => {
    const runtime = { username: 'wrong-var-namespace', 'param.username': 'alice', csrf: 'tok-1', PASSWORD: 'p@ss' }
    const param = describeTemplateReference('param.username', model, runtime)
    expect(param.runtimeValue).toBe('alice')
    expect(describeTemplateReference('data.people.person', model, { 'data.people.person': 'Alice' }).runtimeValue).toBe('Alice')
    expect(describeTemplateReference('param.username', model, { username: 'wrong-var-namespace' }).runtimeValue).toBeUndefined()
    expect(describeTemplateReference('var.constructor', model, {}).runtimeValue).toBeUndefined()
    expect(describeTemplateReference('var.__proto__', model, Object.fromEntries([['__proto__', 'ordinary-binding']]), 'Current paused state').runtimeQualification).toBe('Current paused state')

    const variable = describeTemplateReference('var.csrf', model, runtime)
    expect(variable.runtimeValue).toBe('tok-1')
    expect(variable.status).toBe('known') // promoted from info once resolved

    expect(describeTemplateReference('secret.PASSWORD', model, runtime).runtimeValue).toBeUndefined()
    expect(describeTemplateReference('var.unset', model, runtime).runtimeValue).toBeUndefined()
  })
})

describe('templateTokenAt', () => {
  it('finds the {{...}} token spanning a position and ignores positions outside one', () => {
    const state = stateFor(scriptWithRefs)
    const doc = state.doc.toString()
    const inside = doc.indexOf('param.username') + 2
    const token = templateTokenAt(state, inside)
    expect(token?.expr.trim()).toBe('param.username')

    const outside = doc.indexOf('"protocol"') + 1
    expect(templateTokenAt(state, outside)).toBeNull()
  })
})
