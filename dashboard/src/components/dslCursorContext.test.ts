import { EditorState } from '@codemirror/state'
import { json } from '@codemirror/lang-json'
import { describe, expect, it } from 'vitest'
import {
  cursorOwnsOuterSelectedAction,
  isSensitiveFieldKey,
  normalizeActionFieldTarget,
  parentConfigPath,
  resolveConfigPathWithMapParent,
  resolveDslCursorContextFallback,
  resolveDslCursorContextFromTree,
} from './dslCursorContext'

function stateFor(doc: string): EditorState {
  return EditorState.create({
    doc,
    extensions: [json()],
  })
}

describe('dslCursorContext', () => {
  it('resolves config keys and nested config sections from full script JSON', () => {
    const doc = JSON.stringify({
      name: 'Demo',
      protocol: 'http',
      config: {
        http: {
          tls: {
            min_version: '1.3',
          },
        },
      },
      actions: [],
    }, null, 2)
    const state = stateFor(doc)

    const protocolPos = doc.indexOf('"protocol"') + 3
    const protocolCtx = resolveDslCursorContextFromTree(state, protocolPos, 'script')
    expect(protocolCtx?.scope).toBe('script')
    expect(protocolCtx?.propertyKey).toBe('protocol')

    const minVerPos = doc.indexOf('"min_version"') + 4
    const configCtx = resolveDslCursorContextFromTree(state, minVerPos, 'script')
    expect(configCtx?.scope).toBe('config')
    expect(configCtx?.configPath).toBe('config.http.tls.min_version')

    const sectionPos = doc.indexOf('"http": {') + 2
    const sectionCtx = resolveDslCursorContextFromTree(state, sectionPos, 'script')
    expect(sectionCtx?.scope).toBe('config_section')
    expect(sectionCtx?.propertyKey).toBe('http')
  })

  it('resolves extractors, assertions, params, and sibling action type inside actions', () => {
    const doc = JSON.stringify({
      protocol: 'http',
      actions: [
        {
          name: 'Publish order',
          type: 'http_request',
          target: '/api/orders/{{param.order_id}}',
          extractors: [
            {
              name: 'token',
              source: 'body',
              type: 'json_path',
              on_miss: 'fail',
              scope: {
                redirects: 'include',
              },
            },
          ],
          assertions: [
            {
              type: 'text_contains',
              source: 'headers',
              value: 'ok',
            },
          ],
          think_time: {
            force: true,
          },
          params: {
            stream: 'sse',
          },
        },
      ],
    }, null, 2)
    const state = stateFor(doc)

    const targetTemplatePos = doc.indexOf('{{param.order_id}}') + 5
    const tplCtx = resolveDslCursorContextFromTree(state, targetTemplatePos, 'script')
    expect(tplCtx?.templateToken).toBe('{{param.order_id}}')
    expect(tplCtx?.actionTypeHint).toBe('http_request')
    expect(tplCtx?.actionFieldPath).toBe('target')

    const onMissPos = doc.indexOf('"on_miss"') + 3
    const extCtx = resolveDslCursorContextFromTree(state, onMissPos, 'script')
    expect(extCtx?.scope).toBe('extractor')
    expect(extCtx?.propertyKey).toBe('on_miss')
    expect(extCtx?.actionTypeHint).toBe('http_request')

    const redirectsPos = doc.indexOf('"redirects"') + 3
    const scopeCtx = resolveDslCursorContextFromTree(state, redirectsPos, 'script')
    expect(scopeCtx?.scope).toBe('extractor_scope')
    expect(scopeCtx?.propertyKey).toBe('redirects')

    const assertTypePos = doc.indexOf('"text_contains"') - 8
    const assertCtx = resolveDslCursorContextFromTree(state, assertTypePos, 'script')
    expect(assertCtx?.scope).toBe('assertion')
    expect(assertCtx?.propertyKey).toBe('type')

    const forcePos = doc.indexOf('"force"') + 2
    const forceCtx = resolveDslCursorContextFromTree(state, forcePos, 'script')
    expect(forceCtx?.scope).toBe('config')
    expect(forceCtx?.configPath).toBe('config.think_time.force')

    const paramPos = doc.indexOf('"stream"') + 3
    const paramCtx = resolveDslCursorContextFromTree(state, paramPos, 'script')
    expect(paramCtx?.scope).toBe('action')
    expect(paramCtx?.actionFieldPath).toBe('params.stream')
  })

  it('supports Selected Action JSON rootScope="action" and nested control steps', () => {
    const doc = JSON.stringify({
      name: 'Retry poll',
      type: 'control_loop',
      control: {
        do_while: true,
        steps: [
          {
            name: 'Check job',
            type: 'http_request',
            target: '/jobs/{{fn.random(1,10)}}',
          },
        ],
      },
    }, null, 2)
    const state = stateFor(doc)

    const doWhilePos = doc.indexOf('"do_while"') + 3
    const ctrlCtx = resolveDslCursorContextFromTree(state, doWhilePos, 'action')
    expect(ctrlCtx?.scope).toBe('control')
    expect(ctrlCtx?.actionFieldPath).toBe('control.do_while')
    expect(ctrlCtx?.actionTypeHint).toBe('control_loop')

    const nestedTargetPos = doc.indexOf('{{fn.random(1,10)}}') + 4
    const childCtx = resolveDslCursorContextFromTree(state, nestedTargetPos, 'action')
    expect(childCtx?.scope).toBe('action')
    expect(childCtx?.actionFieldPath).toBe('target')
    expect(childCtx?.templateToken).toBe('{{fn.random(1,10)}}')
    expect(childCtx?.actionTypeHint).toBe('http_request')
  })

  it('handles parameters, data_sources, and textarea fallback mode', () => {
    const doc = JSON.stringify({
      parameters: [{ name: 'uid', type: 'uuid', selection: 'unique' }],
      data_sources: [{ name: 'users', type: 'csv', strategy: 'pop' }],
      actions: [{ name: 'Go', type: 'http_request', target: '/{{fn.uuid()}}' }],
    }, null, 2)
    const state = stateFor(doc)

    const selectionPos = doc.indexOf('"selection"') + 3
    expect(resolveDslCursorContextFromTree(state, selectionPos, 'script')?.scope).toBe('parameter')

    const strategyPos = doc.indexOf('"strategy"') + 3
    expect(resolveDslCursorContextFromTree(state, strategyPos, 'script')?.scope).toBe('data_source')

    const fallbackPos = doc.indexOf('{{fn.uuid()}}') + 3
    const fallbackCtx = resolveDslCursorContextFallback(doc, fallbackPos, 'script')
    expect(fallbackCtx?.templateToken).toBe('{{fn.uuid()}}')
    expect(fallbackCtx?.propertyKey).toBe('target')
  })

  it('ignores unbalanced braces and escaped quotes inside string literals in textarea fallback mode', () => {
    const doc = JSON.stringify({
      actions: [
        {
          name: 'Post payload',
          type: 'http_request',
          body: '{"unbalanced":"{{{","escaped":"\\"test\\""}',
          extractors: [
            {
              name: 'token',
              source: 'body',
              type: 'json_path',
              on_miss: 'fail',
            },
          ],
        },
      ],
    }, null, 2)

    const onMissPos = doc.indexOf('"on_miss"') + 3
    const ctx = resolveDslCursorContextFallback(doc, onMissPos, 'script')
    expect(ctx?.scope).toBe('extractor')
    expect(ctx?.propertyKey).toBe('on_miss')
    expect(ctx?.jsonPath).toEqual(['actions', '[]', 'extractors', '[]', 'on_miss'])
  })

  it('strips outer "script" wrapper in full ScriptEditor DSL documents', () => {
    const wrappedDoc = JSON.stringify({
      script: {
        protocol: 'http',
        config: {
          http: {
            tls: {
              min_version: '1.3',
            },
          },
        },
        actions: [
          {
            name: 'Go',
            type: 'http_request',
            target: '/{{fn.uuid()}}',
          },
        ],
      },
    }, null, 2)
    const state = stateFor(wrappedDoc)

    const minVerPos = wrappedDoc.indexOf('"min_version"') + 4
    const treeCfg = resolveDslCursorContextFromTree(state, minVerPos, 'script')
    expect(treeCfg?.scope).toBe('config')
    expect(treeCfg?.configPath).toBe('config.http.tls.min_version')

    const fbCfg = resolveDslCursorContextFallback(wrappedDoc, minVerPos, 'script')
    expect(fbCfg?.scope).toBe('config')
    expect(fbCfg?.configPath).toBe('config.http.tls.min_version')

    const tplPos = wrappedDoc.indexOf('{{fn.uuid()}}') + 5
    const treeTpl = resolveDslCursorContextFromTree(state, tplPos, 'script')
    expect(treeTpl?.scope).toBe('action')
    expect(treeTpl?.actionFieldPath).toBe('target')
    expect(treeTpl?.templateToken).toBe('{{fn.uuid()}}')
  })

  it('handles 4-level nested control flow, extractor scope key itself, and action think_time overrides', () => {
    const deepDoc = JSON.stringify({
      script: {
        actions: [
          {
            name: 'L1',
            type: 'control_if',
            control: {
              steps: [
                {
                  name: 'L2',
                  type: 'control_loop',
                  control: {
                    steps: [
                      {
                        name: 'L3',
                        type: 'control_if',
                        control: {
                          steps: [
                            {
                              name: 'L4',
                              type: 'control_loop',
                              control: {
                                steps: [
                                  {
                                    name: 'DeepLeaf',
                                    type: 'http_request',
                                    target: '/deep',
                                    think_time: { mean_ms: 250 },
                                    extractors: [
                                      {
                                        name: 'tok',
                                        source: 'body',
                                        type: 'regex',
                                        scope: { redirects: 'include' },
                                      },
                                    ],
                                  },
                                ],
                              },
                            },
                          ],
                        },
                      },
                    ],
                  },
                },
              ],
            },
          },
        ],
      },
    }, null, 2)
    const state = stateFor(deepDoc)

    const redirectsPos = deepDoc.indexOf('"redirects"') + 3
    const deepRedirect = resolveDslCursorContextFromTree(state, redirectsPos, 'script')
    expect(deepRedirect?.scope).toBe('extractor_scope')
    expect(deepRedirect?.actionFieldPath).toBe('redirects')
    expect(deepRedirect?.actionTypeHint).toBe('http_request')

    const scopeKeyPos = deepDoc.indexOf('"scope"') + 2
    const scopeKeyCtx = resolveDslCursorContextFromTree(state, scopeKeyPos, 'script')
    expect(scopeKeyCtx?.scope).toBe('extractor')
    expect(scopeKeyCtx?.propertyKey).toBe('scope')
    expect(scopeKeyCtx?.actionFieldPath).toBe('extractors.scope')

    const meanMsPos = deepDoc.indexOf('"mean_ms"') + 3
    const ttCtx = resolveDslCursorContextFromTree(state, meanMsPos, 'script')
    expect(ttCtx?.scope).toBe('config')
    expect(ttCtx?.configPath).toBe('config.think_time.mean_ms')
    expect(ttCtx?.actionFieldPath).toBe('think_time.mean_ms')
    expect(ttCtx?.scalarValue).toBe(250)
  })

  it('keeps action scope for bare container keys and decodes escaped strings + key-column targets in fallback mode', () => {
    const doc = JSON.stringify({
      actions: [
        {
          name: 'ContainerCheck',
          type: 'http_request',
          target: '/items/{{fn.uuid()}}',
          body: '{"k":"\\"v\\""}',
          extractors: [],
          assertions: [],
          control: { steps: [] },
        },
      ],
    }, null, 2)
    const state = stateFor(doc)

    for (const key of ['extractors', 'assertions', 'control'] as const) {
      const pos = doc.indexOf(`"${key}"`) + 2
      const ctx = resolveDslCursorContextFromTree(state, pos, 'script')
      expect(ctx?.scope).toBe('action')
      expect(ctx?.actionFieldPath).toBe(key)
    }

    // Fallback: clicking the property key "target" must NOT hijack to value's sole template
    const targetKeyPos = doc.indexOf('"target"') + 3
    const targetKeyCtx = resolveDslCursorContextFallback(doc, targetKeyPos, 'script')
    expect(targetKeyCtx?.scope).toBe('action')
    expect(targetKeyCtx?.actionFieldPath).toBe('target')
    expect(targetKeyCtx?.templateToken).toBeNull()

    // Fallback: clicking inside the value string resolves {{fn.uuid()}}
    const targetValPos = doc.indexOf('{{fn.uuid()}}') + 3
    const targetValCtx = resolveDslCursorContextFallback(doc, targetValPos, 'script')
    expect(targetValCtx?.templateToken).toBe('{{fn.uuid()}}')

    // Fallback: escaped quotes in "body" do not truncate stringValue / scalarValue
    const bodyKeyPos = doc.indexOf('"body"') + 2
    const bodyCtx = resolveDslCursorContextFallback(doc, bodyKeyPos, 'script')
    expect(bodyCtx?.stringValue).toBe('{"k":"\\"v\\""}')
    expect(bodyCtx?.scalarValue).toBe('{"k":"\\"v\\""}')
  })

  it('preserves script scope for bare parameters/data_sources and normalizes dfes + nested control paths', () => {
    const doc = JSON.stringify({
      script: {
        data_sources: [{ name: 'users', type: 'csv' }],
        parameters: [{ name: 'uid', type: 'uuid' }],
        actions: [
          {
            name: 'Parse',
            type: 'http_request',
            extractors: [{ name: 't', dfes: [{ type: 'base64' }] }],
          },
        ],
      },
    }, null, 2)
    const state = stateFor(doc)

    const dsPos = doc.indexOf('"data_sources"') + 3
    const dsCtx = resolveDslCursorContextFromTree(state, dsPos, 'script')
    expect(dsCtx?.scope).toBe('script')
    expect(dsCtx?.propertyKey).toBe('data_sources')

    const paramsPos = doc.indexOf('"parameters"') + 3
    const paramsCtx = resolveDslCursorContextFromTree(state, paramsPos, 'script')
    expect(paramsCtx?.scope).toBe('script')
    expect(paramsCtx?.propertyKey).toBe('parameters')

    const dfesTypePos = doc.lastIndexOf('"type"') + 2
    const dfesCtx = resolveDslCursorContextFromTree(state, dfesTypePos, 'script')
    expect(dfesCtx?.scope).toBe('extractor')
    expect(dfesCtx?.actionFieldPath).toBe('extractors.dfes.type')

    expect(normalizeActionFieldTarget('extractors.dfes.type', 'extractor')).toEqual({
      lookupScope: 'extractor',
      lookupKey: 'dfes.type',
      topKey: 'dfes',
    })
    expect(normalizeActionFieldTarget('control.cases.condition.expr', 'control')).toEqual({
      lookupScope: 'control',
      lookupKey: 'expr',
    })
    expect(normalizeActionFieldTarget('control.branches.name', 'control')).toEqual({
      lookupScope: 'control',
      lookupKey: 'name',
      topKey: 'branches',
    })
    expect(normalizeActionFieldTarget('control.branches.steps', 'control')).toEqual({
      lookupScope: 'control',
      lookupKey: 'steps',
    })
    expect(parentConfigPath('config.http.default_headers.Authorization')).toBe('config.http.default_headers')
    expect(parentConfigPath('config.base_url')).toBeNull()
    const fakeLookup = (p: string) => {
      if (p === 'config.http.default_headers') return { path: p, type: 'key_value_map' }
      if (p === 'config.results.csv_exports') return { path: p, type: 'object_list' }
      if (p === 'config.http.timeout_ms') return { path: p, type: 'int' }
      return undefined
    }
    expect(resolveConfigPathWithMapParent('config.http.default_headers.Authorization', fakeLookup)).toEqual({
      field: { path: 'config.http.default_headers', type: 'key_value_map' },
      isDirect: false,
    })
    expect(resolveConfigPathWithMapParent('config.results.csv_exports.name', fakeLookup)).toEqual({
      field: { path: 'config.results.csv_exports', type: 'object_list' },
      isDirect: false,
    })
    expect(resolveConfigPathWithMapParent('config.results.csv_exports.columns.name', fakeLookup)).toEqual({
      field: { path: 'config.results.csv_exports', type: 'object_list' },
      isDirect: false,
    })
    expect(resolveConfigPathWithMapParent('config.results.unknown_list.name', fakeLookup)).toBeUndefined()
    expect(resolveConfigPathWithMapParent('config.http.timeout_ms.extra', fakeLookup)).toBeUndefined()
  })

  it('clamps nested metadata, goal_config, and dataset field paths and refreshes contextKey on live scalar edits', () => {
    const doc = JSON.stringify({
      script: {
        goal_config: {
          transaction_rules: [{ name: 'Checkout', protocol: 'http' }],
        },
        metadata: {
          import: {
            source: 'har',
            inputs: { token: { mode: 'prompt' } },
          },
        },
        data_sources: [
          {
            name: 'users',
            type: 'jsonl',
            fields: { type: '$.user.kind' },
          },
        ],
        actions: [
          {
            name: 'Login',
            type: 'http_request',
            params: { api_key: 'super-secret-value-1' },
            extractors: [{ name: 'sid', on_miss: 'ignore' }],
          },
        ],
      },
    }, null, 2)
    const state = stateFor(doc)

    const goalProtocolPos = doc.indexOf('"protocol"') + 3
    const goalCtx = resolveDslCursorContextFromTree(state, goalProtocolPos, 'script')
    expect(goalCtx?.scope).toBe('script')
    expect(goalCtx?.propertyKey).toBe('goal_config')
    expect(goalCtx?.scalarValue).toBeUndefined()

    const metaSourcePos = doc.indexOf('"source"') + 3
    const metaCtx = resolveDslCursorContextFromTree(state, metaSourcePos, 'script')
    expect(metaCtx?.scope).toBe('script')
    expect(metaCtx?.propertyKey).toBe('metadata')
    expect(metaCtx?.scalarValue).toBeUndefined()

    const metaModePos = doc.indexOf('"mode"') + 3
    const metaModeCtx = resolveDslCursorContextFromTree(state, metaModePos, 'script')
    expect(metaModeCtx?.scope).toBe('script')
    expect(metaModeCtx?.propertyKey).toBe('metadata')

    const dsFieldsNestedTypePos = doc.indexOf('"$.user.kind"') - 5
    const dsFieldsCtx = resolveDslCursorContextFromTree(state, dsFieldsNestedTypePos, 'script')
    expect(dsFieldsCtx?.scope).toBe('data_source')
    expect(dsFieldsCtx?.propertyKey).toBe('fields')
    expect(dsFieldsCtx?.scalarValue).toBeUndefined()

    // Non-type/protocol/version scalar edit updates contextKey immediately.
    const onMissPos = doc.indexOf('"on_miss"') + 3
    const ctxIgnore = resolveDslCursorContextFromTree(state, onMissPos, 'script')
    const editedDoc = doc.replace('"ignore"', '"fail"')
    const ctxFail = resolveDslCursorContextFromTree(stateFor(editedDoc), editedDoc.indexOf('"on_miss"') + 3, 'script')
    expect(ctxIgnore?.scalarValue).toBe('ignore')
    expect(ctxFail?.scalarValue).toBe('fail')
    expect(ctxIgnore?.contextKey).not.toBe(ctxFail?.contextKey)

    // Sensitive key names keep secret values redacted in contextKey while non-secret `key` fields stay visible.
    const apiKeyPos = doc.indexOf('"api_key"') + 3
    const apiKeyCtx = resolveDslCursorContextFromTree(state, apiKeyPos, 'script')
    expect(apiKeyCtx?.contextKey).not.toContain('super-secret-value-1')
    expect(apiKeyCtx?.contextKey).toContain('redacted:set')
    expect(isSensitiveFieldKey('params.api_key')).toBe(true)
    expect(isSensitiveFieldKey('params.key')).toBe(false)
    expect(isSensitiveFieldKey('params.key_name')).toBe(false)

    // Escaped JSON string literals preserve exact raw->unescaped offsets for enclosed {{...}} tokens.
    const escapedDoc = JSON.stringify({
      actions: [
        {
          name: 'EscapedBody',
          type: 'http_request',
          body: '{"a":"1","b":"2","c":"3","d":"4","tok":"{{var.tok}}","z":"{{var.z}}"}',
        },
      ],
    }, null, 2)
    const tokPos = escapedDoc.indexOf('{{var.tok}}') + 6
    const treeTokCtx = resolveDslCursorContextFromTree(stateFor(escapedDoc), tokPos, 'script')
    expect(treeTokCtx?.templateToken).toBe('{{var.tok}}')
    const fbTokCtx = resolveDslCursorContextFallback(escapedDoc, tokPos, 'script')
    expect(fbTokCtx?.templateToken).toBe('{{var.tok}}')

    // Outer selectedAction ownership excludes nested child step paths.
    expect(cursorOwnsOuterSelectedAction({ rootScope: 'action', jsonPath: ['headers'] })).toBe(true)
    expect(cursorOwnsOuterSelectedAction({ rootScope: 'action', jsonPath: ['control', 'steps', '[]', 'headers'] })).toBe(false)
    expect(cursorOwnsOuterSelectedAction({ rootScope: 'script', jsonPath: ['actions', '[]', 'headers'] })).toBe(false)

    // Credential headers, DSN, and connection_string redact in contextKey while token counts and locator URLs remain visible.
    expect(isSensitiveFieldKey('headers.X-API-Key')).toBe(true)
    expect(isSensitiveFieldKey('headers.Authorization')).toBe(true)
    expect(isSensitiveFieldKey('headers.Cookie')).toBe(true)
    expect(isSensitiveFieldKey('config.database.dsn')).toBe(true)
    expect(isSensitiveFieldKey('config.jms.connection_string')).toBe(true)
    expect(isSensitiveFieldKey('params.max_tokens')).toBe(false)
    expect(isSensitiveFieldKey('params.max_history_tokens')).toBe(false)
    expect(isSensitiveFieldKey('params.max_context_tokens')).toBe(false)
    expect(isSensitiveFieldKey('config.kafka.oauth.token_url')).toBe(false)

    const credDoc = JSON.stringify({
      script: {
        config: {
          database: { dsn: 'postgres://user:pass@db:5432/app' },
          jms: { connection_string: 'Endpoint=sb://secret-conn' },
        },
        actions: [
          {
            name: 'CallLlm',
            type: 'llm_request',
            headers: {
              'X-API-Key': 'sk-live-999',
              Authorization: 'Bearer tok-888',
              Cookie: 'sid=secret-cookie',
            },
            params: {
              max_tokens: 2048,
              key: 'public-partition',
            },
          },
        ],
      },
    }, null, 2)
    const credState = stateFor(credDoc)
    const xApiKeyCtx = resolveDslCursorContextFromTree(credState, credDoc.indexOf('"X-API-Key"') + 3, 'script')
    expect(xApiKeyCtx?.contextKey).toContain('redacted:set')
    expect(xApiKeyCtx?.contextKey).not.toContain('sk-live-999')

    const authHeaderCtx = resolveDslCursorContextFromTree(credState, credDoc.indexOf('"Authorization"') + 3, 'script')
    expect(authHeaderCtx?.contextKey).toContain('redacted:set')
    expect(authHeaderCtx?.contextKey).not.toContain('tok-888')

    const cookieHeaderCtx = resolveDslCursorContextFromTree(credState, credDoc.indexOf('"Cookie"') + 3, 'script')
    expect(cookieHeaderCtx?.contextKey).toContain('redacted:set')
    expect(cookieHeaderCtx?.contextKey).not.toContain('secret-cookie')

    const dsnCtx = resolveDslCursorContextFromTree(credState, credDoc.indexOf('"dsn"') + 2, 'script')
    expect(dsnCtx?.contextKey).toContain('redacted:set')
    expect(dsnCtx?.contextKey).not.toContain('postgres://')

    const connStrCtx = resolveDslCursorContextFromTree(credState, credDoc.indexOf('"connection_string"') + 3, 'script')
    expect(connStrCtx?.contextKey).toContain('redacted:set')
    expect(connStrCtx?.contextKey).not.toContain('secret-conn')

    const maxTokensCtx = resolveDslCursorContextFromTree(credState, credDoc.indexOf('"max_tokens"') + 3, 'script')
    expect(maxTokensCtx?.scalarValue).toBe(2048)
    expect(maxTokensCtx?.contextKey).toContain('number:2048')

    // Ordered header_list / default_header_list entries classify sensitivity from sibling header name and fail closed.
    expect(isSensitiveFieldKey('header_list.value')).toBe(true)
    expect(isSensitiveFieldKey('default_header_list.value')).toBe(true)
    const headerListDoc = JSON.stringify({
      script: {
        config: {
          http: {
            default_header_list: [
              { name: 'Authorization', value: 'Bearer top-secret-default' },
              { name: 'Accept', value: 'application/json' },
            ],
          },
        },
        actions: [
          {
            name: 'OrderedHdr',
            type: 'http_request',
            header_list: [
              { name: 'X-API-Key', value: 'sk-ordered-999' },
              { name: 'X-Trace', value: 'trace-123' },
            ],
          },
        ],
      },
    }, null, 2)
    const hlState = stateFor(headerListDoc)
    const defaultSecretPos = headerListDoc.indexOf('"Bearer top-secret-default"') + 4
    const defaultSecretCtx = resolveDslCursorContextFromTree(hlState, defaultSecretPos, 'script')
    expect(defaultSecretCtx?.sensitiveHint).toBe(true)
    expect(defaultSecretCtx?.contextKey).toContain('redacted:set')
    expect(defaultSecretCtx?.contextKey).not.toContain('top-secret-default')

    const defaultAcceptPos = headerListDoc.indexOf('"application/json"') + 4
    const defaultAcceptCtx = resolveDslCursorContextFromTree(hlState, defaultAcceptPos, 'script')
    expect(defaultAcceptCtx?.sensitiveHint).toBe(false)
    expect(defaultAcceptCtx?.contextKey).toContain('s:application/json')

    const actionSecretPos = headerListDoc.indexOf('"sk-ordered-999"') + 4
    const actionSecretCtx = resolveDslCursorContextFromTree(hlState, actionSecretPos, 'script')
    expect(actionSecretCtx?.sensitiveHint).toBe(true)
    expect(actionSecretCtx?.contextKey).toContain('redacted:set')
    expect(actionSecretCtx?.contextKey).not.toContain('sk-ordered-999')

    const actionTracePos = headerListDoc.indexOf('"trace-123"') + 4
    const actionTraceCtx = resolveDslCursorContextFromTree(hlState, actionTracePos, 'script')
    expect(actionTraceCtx?.sensitiveHint).toBe(false)
    expect(actionTraceCtx?.contextKey).toContain('s:trace-123')

    // Fallback mode lacks sibling inspection and fails closed for header_list.value.
    const fbHeaderListCtx = resolveDslCursorContextFallback(headerListDoc, actionTracePos, 'script')
    expect(fbHeaderListCtx?.sensitiveHint).toBe(true)
    expect(fbHeaderListCtx?.contextKey).toContain('redacted:set')

    // Duplicate "name" keys in a header_list object fail closed (last-key-wins may be Authorization).
    const dupHeaderDoc = '{"script":{"actions":[{"name":"Dup","type":"http_request","header_list":[{"name":"Accept","value":"Bearer dup-secret-999","name":"Authorization"}]}]}}'
    const dupState = stateFor(dupHeaderDoc)
    const dupSecretCtx = resolveDslCursorContextFromTree(dupState, dupHeaderDoc.indexOf('"Bearer dup-secret-999"') + 4, 'script')
    expect(dupSecretCtx?.sensitiveHint).toBe(true)
    expect(dupSecretCtx?.contextKey).toContain('redacted:set')
    expect(dupSecretCtx?.contextKey).not.toContain('dup-secret-999')

    // Object with > 32 sibling properties fails closed on sibling header name lookup.
    const extraProps = Array.from({ length: 32 }, (_, idx) => `"k${idx}":"v"`).join(',')
    const manySiblingDoc = `{"script":{"actions":[{"name":"Many","type":"http_request","header_list":[{"name":"Accept",${extraProps},"value":"Bearer many-secret-123"}]}]}}`
    const manyState = stateFor(manySiblingDoc)
    const manySecretCtx = resolveDslCursorContextFromTree(manyState, manySiblingDoc.indexOf('"Bearer many-secret-123"') + 4, 'script')
    expect(manySecretCtx?.sensitiveHint).toBe(true)
    expect(manySecretCtx?.contextKey).toContain('redacted:set')
    expect(manySecretCtx?.contextKey).not.toContain('many-secret-123')

    // Oversized PropertyName (> MAX_STRING_SLICE) returns null safely in both AST and fallback paths.
    const longKey = 'k'.repeat(300)
    const longKeyDoc = `{"script":{"${longKey}":"val"}}`
    const longKeyPos = longKeyDoc.indexOf(longKey) + 5
    expect(resolveDslCursorContextFromTree(stateFor(longKeyDoc), longKeyPos, 'script')).toBeNull()
    expect(resolveDslCursorContextFallback(longKeyDoc, longKeyPos, 'script')).toBeNull()
  })

  it('masks credential field names and sensitive headers under actions[].metadata while keeping benign metadata visible', () => {
    expect(isSensitiveFieldKey('metadata.password')).toBe(true)
    expect(isSensitiveFieldKey('metadata.dsn')).toBe(true)
    expect(isSensitiveFieldKey('metadata.x-api-key')).toBe(true)
    expect(isSensitiveFieldKey('metadata.transaction')).toBe(false)

    const metaDoc = JSON.stringify({
      script: {
        actions: [
          {
            name: 'Login',
            type: 'http_request',
            target: '/login',
            metadata: {
              transaction: 'Login',
              password: 'raw-meta-password',
              dsn: 'postgres://user:secret@host/db',
              'x-api-key': 'ak_live_secret_987',
            },
          },
        ],
      },
    }, null, 2)
    const metaState = stateFor(metaDoc)

    const txCtx = resolveDslCursorContextFromTree(metaState, metaDoc.indexOf('"Login"', metaDoc.indexOf('"metadata"')) + 2, 'script')
    expect(txCtx?.contextKey).toContain('s:Login')

    const pwCtx = resolveDslCursorContextFromTree(metaState, metaDoc.indexOf('"raw-meta-password"') + 4, 'script')
    expect(pwCtx?.actionFieldPath).toBe('metadata.password')
    expect(pwCtx?.contextKey).toContain('redacted:set')
    expect(pwCtx?.contextKey).not.toContain('raw-meta-password')

    const dsnCtx = resolveDslCursorContextFromTree(metaState, metaDoc.indexOf('"postgres://user:secret@host/db"') + 5, 'script')
    expect(dsnCtx?.actionFieldPath).toBe('metadata.dsn')
    expect(dsnCtx?.contextKey).toContain('redacted:set')
    expect(dsnCtx?.contextKey).not.toContain('user:secret')

    const hdrCtx = resolveDslCursorContextFromTree(metaState, metaDoc.indexOf('"ak_live_secret_987"') + 4, 'script')
    expect(hdrCtx?.actionFieldPath).toBe('metadata.x-api-key')
    expect(hdrCtx?.contextKey).toContain('redacted:set')
    expect(hdrCtx?.contextKey).not.toContain('ak_live_secret_987')

    // Nested and dotted metadata credentials must also redact while flat non-secret metadata.headers stays visible.
    expect(isSensitiveFieldKey('metadata.password.raw')).toBe(true)
    expect(isSensitiveFieldKey('metadata.dsn.primary')).toBe(true)
    expect(isSensitiveFieldKey('metadata.password.v1')).toBe(true)
    expect(isSensitiveFieldKey('metadata.auth.raw')).toBe(true)
    expect(isSensitiveFieldKey('metadata.headers.nested.password')).toBe(true)
    expect(isSensitiveFieldKey('metadata.password.headers.Accept')).toBe(true)
    expect(isSensitiveFieldKey('metadata.headers.Authorization')).toBe(true)
    expect(isSensitiveFieldKey('metadata.headers.Accept')).toBe(false)

    const nestedMetaDoc = JSON.stringify({
      script: {
        actions: [
          {
            name: 'Login',
            type: 'http_request',
            target: '/login',
            metadata: {
              password: { raw: 'nested-pw-999', headers: { Accept: 'pw-hdr-444' } },
              dsn: { primary: 'postgres://u:s@host/db' },
              'password.v1': 'dotted-pw-888',
              auth: { raw: 'Bearer nested-tok-777' },
              headers: {
                Accept: 'application/json',
                Authorization: 'Bearer hdr-tok-555',
                nested: { password: 'hdr-nested-pw-666' },
              },
            },
          },
        ],
      },
    }, null, 2)
    const nestedState = stateFor(nestedMetaDoc)

    for (const [needle, secret] of [
      ['"nested-pw-999"', 'nested-pw-999'],
      ['"pw-hdr-444"', 'pw-hdr-444'],
      ['"postgres://u:s@host/db"', 'u:s@host'],
      ['"dotted-pw-888"', 'dotted-pw-888'],
      ['"Bearer nested-tok-777"', 'nested-tok-777'],
      ['"Bearer hdr-tok-555"', 'hdr-tok-555'],
      ['"hdr-nested-pw-666"', 'hdr-nested-pw-666'],
    ] as const) {
      const ctx = resolveDslCursorContextFromTree(nestedState, nestedMetaDoc.indexOf(needle) + 3, 'script')
      expect(ctx?.contextKey).toContain('redacted:set')
      expect(ctx?.contextKey).not.toContain(secret)
    }

    const flatAcceptCtx = resolveDslCursorContextFromTree(nestedState, nestedMetaDoc.indexOf('"application/json"') + 3, 'script')
    expect(flatAcceptCtx?.contextKey).toContain('s:application/json')
    expect(flatAcceptCtx?.sensitiveHint).toBe(false)

    // Round-17 regressions: non-metadata nested/dotted paths, SensitiveName headers, double-metadata,
    // enclosing-sensitive overrides over token-count/locator leaves, and dotted metadata.headers keys.
    expect(isSensitiveFieldKey('headers.nested.password')).toBe(true)
    expect(isSensitiveFieldKey('params.headers.nested.password')).toBe(true)
    expect(isSensitiveFieldKey('headers.password')).toBe(true)
    expect(isSensitiveFieldKey('metadata.headers.password')).toBe(true)
    expect(isSensitiveFieldKey('headers.dsn')).toBe(true)
    expect(isSensitiveFieldKey('params.password.raw')).toBe(true)
    expect(isSensitiveFieldKey('params.password.v1')).toBe(true)
    expect(isSensitiveFieldKey('auth.raw')).toBe(true)
    expect(isSensitiveFieldKey('auth.type')).toBe(false)
    expect(isSensitiveFieldKey('metadata.password.metadata.raw')).toBe(true)
    expect(isSensitiveFieldKey('metadata.password.metadata.headers.Accept')).toBe(true)
    expect(isSensitiveFieldKey('metadata.password.max_tokens')).toBe(true)
    expect(isSensitiveFieldKey('metadata.password.token_url')).toBe(true)
    expect(isSensitiveFieldKey('metadata.headers.X-Session.v1')).toBe(true)
    expect(isSensitiveFieldKey('metadata.headers.Accept.v1')).toBe(false)

    const r17Doc = JSON.stringify({
      script: {
        actions: [
          {
            name: 'R17',
            type: 'http_request',
            headers: {
              Accept: 'text/plain',
              password: 'hdr-pw-secret',
              'X-Session.v1': 'sess-dotted-secret',
              nested: { password: 'hdr-deep-pw' },
            },
            header_list: [
              { name: 'password', value: 'list-pw-secret' },
              { name: 'dsn', value: 'postgres://list-dsn' },
            ],
            params: {
              'password.v1': 'param-dotted-pw',
              password: { raw: 'param-nested-pw' },
              max_tokens: 1024,
            },
            auth: { type: 'bearer', raw: 'Bearer auth-raw-secret' },
            metadata: {
              password: {
                max_tokens: 2048,
                token_url: 'https://issuer.internal/token',
                metadata: { raw: 'double-meta-secret', headers: { Accept: 'double-meta-accept-secret' } },
              },
              headers: {
                'X-Session.v1': 'meta-sess-dotted-secret',
                'Accept.v1': 'application/vnd.custom',
                password: 'meta-hdr-pw-secret',
              },
            },
          },
        ],
      },
    }, null, 2)
    const r17State = stateFor(r17Doc)

    for (const [needle, secret] of [
      ['"hdr-pw-secret"', 'hdr-pw-secret'],
      ['"sess-dotted-secret"', 'sess-dotted-secret'],
      ['"hdr-deep-pw"', 'hdr-deep-pw'],
      ['"list-pw-secret"', 'list-pw-secret'],
      ['"postgres://list-dsn"', 'list-dsn'],
      ['"param-dotted-pw"', 'param-dotted-pw'],
      ['"param-nested-pw"', 'param-nested-pw'],
      ['"Bearer auth-raw-secret"', 'auth-raw-secret'],
      ['2048', '2048'],
      ['"https://issuer.internal/token"', 'issuer.internal'],
      ['"double-meta-secret"', 'double-meta-secret'],
      ['"double-meta-accept-secret"', 'double-meta-accept-secret'],
      ['"meta-sess-dotted-secret"', 'meta-sess-dotted-secret'],
      ['"meta-hdr-pw-secret"', 'meta-hdr-pw-secret'],
    ] as const) {
      const ctx = resolveDslCursorContextFromTree(r17State, r17Doc.indexOf(needle) + 1, 'script')
      expect(ctx?.sensitiveHint).toBe(true)
      expect(ctx?.contextKey).toContain('redacted:set')
      expect(ctx?.contextKey).not.toContain(secret)
    }

    for (const needle of ['"text/plain"', '"bearer"', '"application/vnd.custom"', '1024'] as const) {
      const ctx = resolveDslCursorContextFromTree(r17State, r17Doc.indexOf(needle) + 1, 'script')
      expect(ctx?.sensitiveHint).toBe(false)
      expect(ctx?.contextKey).not.toContain('redacted:')
    }

    // Round-18 regressions: multi-segment sensitive ancestors before headers, nested SensitiveHeader names,
    // dotted headers.<SensitiveHeader>.v1, nested objects inside header_list[].value, and >258-char secrets.
    expect(isSensitiveFieldKey('metadata.api.key.headers.Accept')).toBe(true)
    expect(isSensitiveFieldKey('headers.nested.X-Functions-Key')).toBe(true)
    expect(isSensitiveFieldKey('metadata.headers.nested.X-Functions-Key')).toBe(true)
    expect(isSensitiveFieldKey('headers.nested.Ocp-Apim-Subscription-Key')).toBe(true)
    expect(isSensitiveFieldKey('headers.X-Functions-Key.v1')).toBe(true)
    expect(isSensitiveFieldKey('metadata.headers.X-Functions-Key.v1')).toBe(true)
    expect(isSensitiveFieldKey('headers.X-Functions-Key.headers.Accept')).toBe(true)
    expect(isSensitiveFieldKey('metadata.headers.X-Functions-Key.headers.Accept')).toBe(true)
    expect(isSensitiveFieldKey('headers.X-Functions-Key.headers.max_tokens')).toBe(true)
    expect(isSensitiveFieldKey('header_list.value.nested')).toBe(true)

    const longSecret = `long-fn-secret-${'x'.repeat(260)}`
    const r18Doc = JSON.stringify({
      script: {
        actions: [
          {
            name: 'R18',
            type: 'http_request',
            headers: {
              nested: {
                'X-Functions-Key': 'fn-secret-nested',
                Accept: 'text/plain',
              },
              'X-Functions-Key': {
                headers: {
                  Accept: 'fn-subhdr-accept-secret',
                  max_tokens: 4096,
                },
              },
              longNested: {
                'X-Functions-Key': longSecret,
              },
            },
            header_list: [
              { name: 'Authorization', value: { nested: 'hl-nested-obj-secret' } },
            ],
            metadata: {
              api: { key: { headers: { Accept: 'api-key-accept-secret' } } },
              headers: {
                nested: { 'X-Functions-Key': 'meta-fn-nested-secret' },
                'X-Functions-Key': { headers: { Accept: 'meta-fn-subhdr-accept-secret' } },
              },
            },
          },
        ],
      },
    }, null, 2)
    const r18State = stateFor(r18Doc)

    for (const [needle, secret] of [
      ['"fn-secret-nested"', 'fn-secret-nested'],
      ['"fn-subhdr-accept-secret"', 'fn-subhdr-accept-secret'],
      ['4096', '4096'],
      ['"hl-nested-obj-secret"', 'hl-nested-obj-secret'],
      ['"api-key-accept-secret"', 'api-key-accept-secret'],
      ['"meta-fn-nested-secret"', 'meta-fn-nested-secret'],
      ['"meta-fn-subhdr-accept-secret"', 'meta-fn-subhdr-accept-secret'],
    ] as const) {
      const pos = r18Doc.indexOf(needle) + 1
      const treeCtx = resolveDslCursorContextFromTree(r18State, pos, 'script')
      expect(treeCtx?.sensitiveHint).toBe(true)
      expect(treeCtx?.contextKey).toContain('redacted:set')
      expect(treeCtx?.contextKey).not.toContain(secret)

      const fbCtx = resolveDslCursorContextFallback(r18Doc, pos, 'script')
      expect(fbCtx?.sensitiveHint).toBe(true)
      expect(fbCtx?.contextKey).toContain('redacted:set')
      expect(fbCtx?.contextKey).not.toContain(secret)
    }

    // Long (>258 char) scalar omits scalarValue slice, but still populates sensitiveHint = true.
    const longCtx = resolveDslCursorContextFromTree(r18State, r18Doc.indexOf(longSecret) - 10, 'script')
    expect(longCtx?.scalarValue).toBeUndefined()
    expect(longCtx?.sensitiveHint).toBe(true)
  })
})
