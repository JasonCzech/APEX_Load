// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { LIVE_TABLE_SPEC } from './catalogActionFormFixture'
import { setCachedDslActionCatalog } from './dslActionCatalog'
import { resetCachedDslHelpCatalogForTests, setCachedDslHelpCatalogForTests } from './dslHelpCatalog'
import { GENERATED_DSL_HELP_CATALOG } from '../test/generated/dslHelpCatalogFixture'
import { ScriptContextualHelpPanel } from './ScriptContextualHelpPanel'
import type { ScriptActionDefinition, ScriptDefinition } from '../types/scripts'

const sampleScript: ScriptDefinition = {
  name: 'Catalog Help Script',
  version: '1.0',
  protocol: 'http',
  config: {
    base_url: 'https://shop.internal',
  },
  actions: [
    {
      name: 'CreateOrder',
      type: 'http_request',
      method: 'POST',
      target: 'https://shop.internal/orders',
    },
  ],
  parameters: [
    {
      name: 'order_token',
      type: 'file',
      data_source: 'tokens',
      column: 'token',
      update: 'once',
      block_size: 10,
      start_row: 2,
    },
  ],
  data_sources: [
    {
      name: 'tokens',
      type: 'csv',
      strategy: 'sequential',
      first_row_header: true,
      columns: ['token', 'tenant'],
      inline_data: 'token,tenant\nt1,acme\nt2,globex',
    },
  ],
}

describe('ScriptContextualHelpPanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
    setCachedDslHelpCatalogForTests(GENERATED_DSL_HELP_CATALOG)
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    setCachedDslActionCatalog(null)
    resetCachedDslHelpCatalogForTests()
  })

  it('shows a conditionally sealed field\'s script value, hiding only URL userinfo', () => {
    const configCursor = (path: string, key: string, value: string) => ({
      jsonPath: ['script', ...path.split('.')],
      propertyKey: key,
      stringValue: value,
      scalarValue: value,
      templateToken: null,
      scope: 'config' as const,
      rootScope: 'script' as const,
      configPath: path,
      actionTypeHint: null,
      actionFieldPath: null,
      contextKey: `config|${key}|${path}||||`,
    })
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={configCursor('config.base_url', 'base_url', 'https://shop.internal')}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const baseUrlText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(baseUrlText).toContain('Base URL')
    expect(baseUrlText).toContain('https://shop.internal')
    expect(baseUrlText).not.toContain('Set (masked)')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={configCursor('config.http.proxy.url', 'url', 'http://proxy-user:proxy-pass@proxy.example.test:8080')}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const proxyText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(proxyText).toContain('@proxy.example.test:8080')
    expect(proxyText).not.toContain('proxy-pass')
    expect(proxyText).not.toContain('proxy-user')
  })

  it('resolves catalog action help with HTTP method fallback and triggers Ask agent', () => {
    const onAskAgent = vi.fn()
    setCachedDslActionCatalog({
      protocols: ['http'],
      common_fields: [],
      actions: [
        {
          type: 'POST',
          protocols: ['http'],
          summary: 'Dispatches an HTTP POST request.',
          fields: [{ name: 'target', label: 'URL target', required: true, kind: 'string', doc: 'Target URI.' }],
        },
      ],
    })

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={sampleScript.actions[0]}
          selectedActionPath="script.actions[0]"
          onAskAgent={onAskAgent}
        />,
      )
    })

    const card = container.querySelector('[data-testid="contextual-help-card"]')
    expect(card?.textContent).toContain('CreateOrder')
    expect(card?.textContent).toContain('Dispatches an HTTP POST request.')
    expect(card?.textContent).toContain('URL target')

    act(() => {
      container.querySelector<HTMLButtonElement>('[data-testid="contextual-help-ask-agent"]')?.click()
    })
    expect(onAskAgent).toHaveBeenCalledWith(expect.stringContaining('CreateOrder'))
  })

  it('renders parameter refresh/allocation rules, dataset stats, and shared table guidance', () => {
    const onAskAgent = vi.fn()
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          selectedParameter={sampleScript.parameters?.[0]}
          dataWorkspaceSection="parameters"
          onAskAgent={onAskAgent}
        />,
      )
    })
    expect(container.textContent).toContain('Once per virtual user')
    expect(container.textContent).toContain('10 rows per VUser · starts at row 2')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={sampleScript.data_sources?.[0]}
          onAskAgent={onAskAgent}
        />,
      )
    })
    expect(container.textContent).toContain('tokens')
    expect(container.textContent).toContain('{{data.tokens.<column>}}')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="shared"
          selectedSharedAlias="promo_queue"
          onAskAgent={onAskAgent}
        />,
      )
    })
    expect(container.textContent).toContain('promo_queue')
    expect(container.textContent).toContain('FIFO queues')
  })

  it('renders debug replay step diagnosis with unresolved variables', () => {
    const onAskAgent = vi.fn()
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="debug-replay"
          script={sampleScript}
          replayEvent={{
            phase: 'action',
            action_name: 'Checkout',
            action_type: 'http_request',
            method: 'POST',
            target: 'https://shop.internal/checkout',
            status_code: 403,
            success: false,
            started_at: '2026-11-16T00:00:00Z',
            completed_at: '2026-11-16T00:00:01Z',
            duration_ms: 48,
            diagnosis: {
              category: 'correlation_missing',
              severity: 'error',
              cause: 'CSRF token header was empty or stale.',
              action: 'Extract csrf_token from login response.',
              unresolved_variables: ['csrf_token'],
            },
          }}
          onAskAgent={onAskAgent}
        />,
      )
    })

    expect(container.querySelector('[data-testid="contextual-help-diagnosis"]')?.textContent).toContain(
      'CSRF token header was empty or stale.',
    )
    expect(container.textContent).toContain('{{var.csrf_token}}')
  })

  it('resolves dotted discriminator variants such as live_table params.operation and ignores selectedParameter outside parameters section', () => {
    const firstVariant = LIVE_TABLE_SPEC.variants![0]
    setCachedDslActionCatalog({
      protocols: ['http'],
      common_fields: [],
      actions: [LIVE_TABLE_SPEC],
    })

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{
            name: 'NextUser',
            type: 'live_table',
            target: '',
            params: { operation: firstVariant.value },
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })

    const card = container.querySelector('[data-testid="contextual-help-card"]')
    expect(card?.textContent).toContain(firstVariant.label)
    expect(card?.textContent).toContain(firstVariant.summary)

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedParameter={sampleScript.parameters?.[0]}
          selectedDataSource={null}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('Data and parameters')
    expect(container.textContent).not.toContain('Once per virtual user')
  })

  it('prioritizes variant.required fields, omits trailing dot on empty column, and labels external file datasets', () => {
    const requiredVariant = LIVE_TABLE_SPEC.variants!.find(variant => (variant.required?.length ?? 0) > 0)!
    const requiredFieldName = requiredVariant.required![0]
    const requiredFieldMeta = LIVE_TABLE_SPEC.fields?.find(field => field.name === requiredFieldName)
    setCachedDslActionCatalog({
      protocols: ['http'],
      common_fields: [],
      actions: [LIVE_TABLE_SPEC],
    })

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{
            name: 'MutateTable',
            type: 'live_table',
            target: '',
            params: { operation: requiredVariant.value },
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })

    const fieldsBlock = container.querySelector('[data-testid="contextual-help-action-fields"]')
    expect(fieldsBlock?.textContent).toContain(requiredFieldMeta?.label || requiredFieldName)
    expect(fieldsBlock?.textContent).toContain('Required')

    // Parameter referencing data_source without column omits trailing dot.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="parameters"
          selectedParameter={{
            name: 'whole_source',
            type: 'file',
            data_source: 'tokens',
            update: 'each_iteration',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('tokens')
    expect(container.textContent).not.toContain('tokens.')

    // External file dataset without inline_data displays 'External file' instead of 0 rows.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={{
            name: 'bulk_users',
            type: 'file',
            strategy: 'sequential',
            first_row_header: false,
            path: '/data/bulk_users.csv',
            columns: ['email'],
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('External file')

    // Inline header-row CSV with columns: [] and quoted multiline cells counts real columns and logical rows.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={{
            name: 'multiline_csv',
            type: 'csv',
            strategy: 'sequential',
            first_row_header: true,
            columns: [],
            inline_data: 'id,notes,region\n1,"line one\nline two",us-east\n2,single,eu-west',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const kvRows = Array.from(container.querySelectorAll('.runtime-help-kv div')).map(el => el.textContent?.trim())
    expect(kvRows).toContain('Columns3')
    expect(kvRows).toContain('Rows2')

    // JSONL dataset reads fields keys cleanly.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={{
            name: 'json_events',
            type: 'jsonl',
            strategy: 'sequential',
            first_row_header: false,
            fields: { user: 'a', token: 'b' },
            inline_data: '{"user":"u1","token":"t1"}\n{"user":"u2","token":"t2"}',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const jsonlKvRows = Array.from(container.querySelectorAll('.runtime-help-kv div')).map(el => el.textContent?.trim())
    expect(jsonlKvRows).toContain('Columns2')
    expect(jsonlKvRows).toContain('Rows2')

    // Inline type: 'file' asset without columns shows {{file.<name>}} non-tabular guidance rather than 0 rows/columns.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={{
            name: 'client_cert',
            type: 'file',
            strategy: 'sequential',
            first_row_header: false,
            encoding: 'base64',
            inline_data: 'LS0tLS1CRUdJTi...',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('{{file.client_cert}}')
    expect(container.textContent).toContain('Inline payload')
    expect(container.textContent).toContain('Base64 binary')
    expect(container.textContent).not.toContain('Rows0')

    // data_pool link shows pool name/id and advisory column count without inline row counts.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={{
            name: 'shared_accounts',
            type: 'data_pool',
            pool_id: 'pool-1',
            pool_name: 'QA Accounts',
            strategy: 'sequential',
            first_row_header: false,
            columns: ['email', 'tier'],
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('Data pool link')
    expect(container.textContent).toContain('QA Accounts')
    expect(container.textContent).not.toContain('Rows0')

    // Unbound data_pool link clearly prompts to select a data pool, and pool_id focus shows field docs.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={{
            name: 'shared_accounts',
            type: 'data_pool',
            pool_id: '',
            pool_name: 'Old Accounts',
            strategy: 'sequential',
            first_row_header: false,
            columns: ['email'],
          }}
          focusedDataField={{ kind: 'data_source', name: 'pool_id' }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('data_source.pool_id')
    expect(container.textContent).toContain('Data pool')
    expect(container.textContent).toContain('Associates this script dataset with a project-scoped data pool')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={{
            name: 'shared_accounts',
            type: 'data_pool',
            pool_id: '',
            pool_name: 'Old Accounts',
            strategy: 'sequential',
            first_row_header: false,
            columns: ['email'],
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('Unbound (select a data pool)')
  })

  it('renders selected step catalog help on debug-replay before replay runs', async () => {
    setCachedDslActionCatalog({
      protocols: ['http'],
      common_fields: [],
      actions: [
        {
          type: 'GET',
          protocols: ['http'],
          summary: 'Sends an HTTP GET request before replay.',
          fields: [{ name: 'target', label: 'Target URL', required: true, kind: 'string', doc: 'Target endpoint.' }],
        },
      ],
    })
    await act(async () => {
      root.render(
        <ScriptContextualHelpPanel
          surface="debug-replay"
          script={sampleScript}
          replayEvent={null}
          selectedAction={{ name: 'FetchHome', type: 'http_request', method: 'GET', target: '/home' }}
          selectedActionPath="actions[0]"
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('FetchHome')
    expect(container.textContent).toContain('Sends an HTTP GET request before replay.')
  })

  it('explains DSL config paths, keywords, and template functions when dslCursorContext is provided', async () => {
    const onAskAgent = vi.fn()
    const onClear = vi.fn()

    await act(async () => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={{
            ...sampleScript,
            config: {
              ...sampleScript.config,
              http: { tls: { min_version: '1.3' } },
            },
          }}
          dslCursorContext={{
            jsonPath: ['config', 'http', 'tls', 'min_version'],
            propertyKey: 'min_version',
            stringValue: '1.3',
            templateToken: null,
            scope: 'config',
            configPath: 'config.http.tls.min_version',
            actionTypeHint: null,
            actionFieldPath: null,
            contextKey: 'config|min_version|config.http.tls.min_version',
          }}
          onClearFieldSelection={onClear}
          onAskAgent={onAskAgent}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('config.http.tls.min_version')
    expect(container.textContent).toContain('1.3')

    await act(async () => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          dslCursorContext={{
            jsonPath: ['actions', '[]', 'extractors', '[]', 'on_miss'],
            propertyKey: 'on_miss',
            stringValue: 'fail',
            templateToken: null,
            scope: 'extractor',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'extractors.on_miss',
            contextKey: 'extractor|on_miss',
          }}
          onClearFieldSelection={onClear}
          onAskAgent={onAskAgent}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('On Extractor Miss Policy')
    expect(container.querySelector('[data-testid="contextual-help-options"]')?.textContent).toContain('fail')

    await act(async () => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          dslCursorContext={{
            jsonPath: ['actions', '[]', 'target'],
            propertyKey: 'target',
            stringValue: '/items/{{fn.random(1,10)}}',
            templateToken: '{{fn.random(1,10)}}',
            scope: 'action',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'target',
            contextKey: 'action|target|{{fn.random(1,10)}}',
          }}
          onClearFieldSelection={onClear}
          onAskAgent={onAskAgent}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('{{fn.random(min,max)}}')
    expect(container.textContent).toContain('Samples a fresh integer')

    container.querySelector<HTMLButtonElement>('[data-testid="contextual-help-clear-selection"]')?.click()
    expect(onClear).toHaveBeenCalledTimes(1)
  })

  it('explains focused Action editor fields, Parameter/Dataset fields, Source Mapping rows, and Debug Summary', async () => {
    setCachedDslActionCatalog({
      protocols: ['http'],
      common_fields: [],
      actions: [LIVE_TABLE_SPEC],
    })

    await act(async () => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{ name: 'PopWork', type: 'live_table', target: '', params: { alias: 'work', operation: 'pop' } }}
          focusedActionField="params.operation"
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('Operation')
    expect(container.textContent).toContain('Atomic live-table operation')

    await act(async () => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={sampleScript.actions[0]}
          focusedActionField="extractors.source"
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('Extraction Response Surface')
    expect(container.querySelector('[data-testid="contextual-help-options"]')?.textContent).toContain('cookies')

    await act(async () => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          selectedParameter={sampleScript.parameters?.[0]}
          dataWorkspaceSection="parameters"
          focusedDataField={{ kind: 'parameter', name: 'selection' }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('parameter.selection')
    expect(container.querySelector('[data-testid="contextual-help-options"]')?.textContent).toContain('unique')

    await act(async () => {
      root.render(
        <ScriptContextualHelpPanel
          surface="imported-metadata"
          script={sampleScript}
          selectedSourceMapping={{
            id: 'map-1',
            source_file: 'Action.c',
            start_line: 42,
            function: 'web_submit_data',
            status: 'converted',
            support_mode: 'native',
            target_path: 'actions[0]',
            notes: 'Converted POST form request.',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('web_submit_data')
    expect(container.textContent).toContain('Converted POST form request.')

    await act(async () => {
      root.render(
        <ScriptContextualHelpPanel
          surface="debug-replay"
          debugActiveSubTab="debug-summary"
          script={sampleScript}
          replayEvent={null}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('Debug run summary')

    await act(async () => {
      root.render(
        <ScriptContextualHelpPanel
          surface="debug-replay"
          debugActiveSubTab="saved-runs"
          script={sampleScript}
          replayEvent={null}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('Saved debug runs')
    expect(container.textContent).toContain('90 days')
  })

  it('prevents cross-scope keyword collisions, reads array/action-local values accurately, and avoids params fallback hijacking', () => {
    setCachedDslActionCatalog({
      protocols: ['http'],
      common_fields: [],
      actions: [
        {
          type: 'http_sequence',
          protocols: ['http'],
          summary: 'Executes HTTP sub-requests.',
          fields: [
            { name: 'params.execution_mode', kind: 'enum', doc: 'Sequential or parallel sequence execution.' },
          ],
        },
      ],
    })

    // 1. Nested object_list config key `config.results.csv_exports[0].name` resolves `config.results.csv_exports` (never `script.name`),
    //    while an unknown nested config array `config.results.unknown_exports[0].name` still falls back cleanly to Overview.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['config', 'results', 'csv_exports', '[]', 'name'],
            propertyKey: 'name',
            stringValue: 'orders.csv',
            templateToken: null,
            scope: 'config',
            configPath: 'config.results.csv_exports.name',
            actionTypeHint: null,
            actionFieldPath: null,
            contextKey: 'config|name|config.results.csv_exports.name||||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const csvExportFocusText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(csvExportFocusText).toContain('config.results.csv_exports')
    expect(csvExportFocusText).not.toContain('orders.csv')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['config', 'results', 'unknown_exports', '[]', 'name'],
            propertyKey: 'name',
            stringValue: 'orders.csv',
            templateToken: null,
            scope: 'config',
            configPath: 'config.results.unknown_exports.name',
            actionTypeHint: null,
            actionFieldPath: null,
            contextKey: 'config|name|config.results.unknown_exports.name||||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')).toBeNull()
    expect(container.textContent).toContain('DSL view')

    // 2. Action-local `think_time.mean_ms` in Full Script JSON uses cursor scalarValue instead of script.config or outline step.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={{ ...sampleScript, config: { ...sampleScript.config, think_time: { type: 'fixed', mean_ms: 1000 } } }}
          selectedAction={{ ...sampleScript.actions[0], think_time: { type: 'fixed', mean_ms: 900 } }}
          dslCursorContext={{
            jsonPath: ['actions', '[]', 'think_time', 'mean_ms'],
            propertyKey: 'mean_ms',
            stringValue: null,
            scalarValue: 250,
            templateToken: null,
            scope: 'config',
            rootScope: 'script',
            configPath: 'config.think_time.mean_ms',
            actionTypeHint: 'http_request',
            actionFieldPath: 'think_time.mean_ms',
            contextKey: 'config|mean_ms|config.think_time.mean_ms|http_request|think_time.mean_ms||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('250')
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).not.toContain('1000')
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).not.toContain('900')

    // 2b. Map subkey `actions[0].metadata.protocol` resolves `action.metadata`, NOT `script.protocol`.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={sampleScript.actions[0]}
          dslCursorContext={{
            jsonPath: ['actions', '[]', 'metadata', 'protocol'],
            propertyKey: 'protocol',
            stringValue: 'http',
            scalarValue: 'http',
            templateToken: null,
            scope: 'action',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'metadata.protocol',
            contextKey: 'action|protocol||http_request|metadata.protocol||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const metaCardText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(metaCardText).toContain('metadata.protocol')
    expect(metaCardText).toContain('Action Metadata')
    expect(metaCardText).not.toContain('Primary Execution Protocol')

    // 3. Array-backed `extractors.on_miss` uses cursor stringValue for Current value/Active option, and omits bogus Not set in form view.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={sampleScript.actions[0]}
          dslCursorContext={{
            jsonPath: ['actions', '[]', 'extractors', '[]', 'on_miss'],
            propertyKey: 'on_miss',
            stringValue: 'fail',
            templateToken: null,
            scope: 'extractor',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'extractors.on_miss',
            contextKey: 'extractor|on_miss||http_request|extractors.on_miss||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('Current valuefail')
    expect(container.querySelector('[data-testid="contextual-help-options"] [data-current="true"]')?.textContent).toContain('fail')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={sampleScript.actions[0]}
          focusedActionField="extractors.source"
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).not.toContain('Current value')

    // 4. Spec-backed `params.execution_mode` does not inherit `action.params` generic title/example.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{ name: 'Seq', type: 'http_sequence', target: '', params: { execution_mode: 'parallel' } }}
          focusedActionField="params.execution_mode"
          onAskAgent={vi.fn()}
        />,
      )
    })
    const seqCard = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(seqCard).toContain('Execution Mode')
    expect(seqCard).not.toContain('Action Parameters Object')
    expect(seqCard).not.toContain('wait_ms')

    // 5. Uncataloged `params.record_type` uses humanized title rather than generic "Action Parameters Object".
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{ name: 'DnsStep', type: 'dns_query', target: 'example.com', params: { record_type: 'A' } }}
          focusedActionField="params.record_type"
          onAskAgent={vi.fn()}
        />,
      )
    })
    const dnsCard = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(dnsCard).toContain('Record Type')
    expect(dnsCard).not.toContain('Action Parameters Object')

    // 6. Bare container key `"extractors"` (`scope: 'action'`) resolves `action.extractors`.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={sampleScript.actions[0]}
          dslCursorContext={{
            jsonPath: ['actions', '[]', 'extractors'],
            propertyKey: 'extractors',
            stringValue: null,
            templateToken: null,
            scope: 'action',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'extractors',
            contextKey: 'action|extractors||http_request|extractors||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('Dynamic Variable Extractors')

    // 7. Top-level container keys `parameters` / `data_sources` and `scalarValue` key-click highlighting.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'parameters'],
            propertyKey: 'parameters',
            stringValue: null,
            templateToken: null,
            scope: 'script',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: null,
            actionFieldPath: null,
            contextKey: 'script|parameters|||||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('script.parameters')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'protocol'],
            propertyKey: 'protocol',
            stringValue: null,
            scalarValue: 'http',
            templateToken: null,
            scope: 'script',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: null,
            actionFieldPath: null,
            contextKey: 'script|protocol|||||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-options"] [data-current="true"]')?.textContent).toContain('http')

    // 8. Nested `extractors[].dfes[].type` resolves extractor.dfes (not extractor.type) and `control.cases.condition.expr` resolves CEL Condition Expression.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={sampleScript.actions[0]}
          dslCursorContext={{
            jsonPath: ['actions', '[]', 'extractors', '[]', 'dfes', '[]', 'type'],
            propertyKey: 'type',
            stringValue: 'base64',
            scalarValue: 'base64',
            templateToken: null,
            scope: 'extractor',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'extractors.dfes.type',
            contextKey: 'extractor|type||http_request|extractors.dfes.type||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const dfesText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(dfesText).toContain('Data Format')
    expect(dfesText).not.toContain('Extractor Matcher Type')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={sampleScript.actions[0]}
          dslCursorContext={{
            jsonPath: ['actions', '[]', 'control', 'cases', '[]', 'condition', 'expr'],
            propertyKey: 'expr',
            stringValue: 'status == 200',
            scalarValue: 'status == 200',
            templateToken: null,
            scope: 'control',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: 'control_switch',
            actionFieldPath: 'control.cases.condition.expr',
            contextKey: 'control|expr||control_switch|control.cases.condition.expr||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('CEL Condition Expression')

    // 9. Clamped metadata/goal_config, strict root scoping, map config fallback, control condition value & branches.name, and parameter cursor scalar highlighting.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={sampleScript.actions[0]}
          dslCursorContext={{
            jsonPath: ['script', 'metadata', 'import', 'source'],
            propertyKey: 'metadata',
            stringValue: null,
            templateToken: null,
            scope: 'script',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: null,
            actionFieldPath: null,
            contextKey: 'script|metadata|||||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const metaRootText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(metaRootText).toContain('Script Metadata')
    expect(metaRootText).not.toContain('Extractor')

    // Unknown root property in `script` scope must NOT leak across scopes to `extractor.source`.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={sampleScript.actions[0]}
          dslCursorContext={{
            jsonPath: ['script', 'source'],
            propertyKey: 'source',
            stringValue: 'custom',
            templateToken: null,
            scope: 'script',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: null,
            actionFieldPath: null,
            contextKey: 'script|source|||||s:custom',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')).toBeNull()

    // Control condition form fields resolve `control.condition.op` (and legacy `control.op`) live values + option highlight,
    // while `control.cases.condition.op` suppresses bogus Current value: Not set and `control.branches.name` falls back to Parallel Branches.
    const controlIfAction: ScriptActionDefinition = {
      name: 'CheckState',
      type: 'control_if',
      target: '',
      control: { condition: { left: '{{var.status}}', op: 'eq', right: 'ready' }, steps: [] },
    }
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={controlIfAction}
          focusedActionField="control.condition.op"
          onAskAgent={vi.fn()}
        />,
      )
    })
    const ctrlCondText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(ctrlCondText).toContain('Current value')
    expect(ctrlCondText).toContain('eq')
    expect(container.querySelector('[data-testid="contextual-help-options"] [data-current="true"]')?.textContent).toContain('eq')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{
            name: 'SwitchRoute',
            type: 'control_switch',
            target: '',
            control: { cases: [{ condition: { op: 'eq', left: '{{var.x}}', right: '1' }, steps: [] }] },
          }}
          focusedActionField="control.cases.condition.op"
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).not.toContain('Not set')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{ name: 'FanOut', type: 'control_parallel', target: '', control: { branches: [{ name: 'b1', steps: [] }, { name: 'b2', steps: [] }] } }}
          focusedActionField="control.branches.name"
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('Parallel Branches')

    // Parameter cursor in JSON renders scalarValue Current value + active option badge.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'parameters', '[]', 'selection'],
            propertyKey: 'selection',
            stringValue: 'random',
            scalarValue: 'random',
            templateToken: null,
            scope: 'parameter',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: null,
            actionFieldPath: null,
            contextKey: 'parameter|selection|||||s:random',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const paramCursorText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(paramCursorText).toContain('Current value')
    expect(paramCursorText).toContain('random')
    expect(container.querySelector('[data-testid="contextual-help-options"] [data-current="true"]')?.textContent).toContain('random')

    // Map config entry falls back to parent catalog field `config.http.default_headers`.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={{ ...sampleScript, config: { ...sampleScript.config, http: { default_headers: { Authorization: 'Bearer tok' } } } }}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'config', 'http', 'default_headers', 'Authorization'],
            propertyKey: 'Authorization',
            stringValue: 'Bearer tok',
            scalarValue: 'Bearer tok',
            templateToken: null,
            scope: 'config',
            rootScope: 'script',
            configPath: 'config.http.default_headers.Authorization',
            actionTypeHint: null,
            actionFieldPath: null,
            contextKey: 'config|Authorization|config.http.default_headers.Authorization||||redacted:set',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('config.http.default_headers')
  })

  it('does not let action value fields shadow assertion.value and renders params.operation docs for live_table', () => {
    setCachedDslActionCatalog({
      protocols: ['http', 'browser'],
      common_fields: [],
      actions: [
        LIVE_TABLE_SPEC,
        {
          type: 'browser_fill',
          protocols: ['browser'],
          summary: 'Fills an input element.',
          fields: [
            { name: 'target', label: 'Selector', required: true, kind: 'string', doc: 'Target element selector.' },
            { name: 'value', label: 'Fill Text', kind: 'string', doc: 'Text to enter; empty string clears the field and template variables are expanded.' },
          ],
        },
      ],
    })
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={{ ...sampleScript, protocol: 'browser' }}
          selectedAction={{ name: 'FillName', type: 'browser_fill', target: '#name', assertions: [{ type: 'contains', source: 'body', value: 'ok' }] }}
          focusedActionField="assertions.value"
          onAskAgent={vi.fn()}
        />,
      )
    })
    const assertionValueText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(assertionValueText).toContain('assertions.value')
    expect(assertionValueText).toContain('Pattern / Text / Header Name')
    expect(assertionValueText).toContain('template substitution matched literally')
    expect(assertionValueText).not.toContain('Text to enter')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{ name: 'QueueStep', type: 'live_table', target: '', params: { alias: 'orders', operation: 'next' } }}
          focusedActionField="params.operation"
          onAskAgent={vi.fn()}
        />,
      )
    })
    const liveTableOpText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(liveTableOpText).toContain('Operation')
    expect(liveTableOpText).toContain('params.operation')
    expect(liveTableOpText).toContain('Atomic live-table operation to execute')
    expect(container.querySelector('[data-testid="contextual-help-options"] [data-current="true"]')?.textContent).toContain('next')
  })

  it('suppresses outer selectedAction on nested child cursors, renders Not set for empty sensitive maps, and keeps non-secret params.key readable', () => {
    setCachedDslActionCatalog({
      protocols: ['http', 'browser'],
      common_fields: [],
      actions: [
        {
          type: 'browser_press_key',
          protocols: ['browser'],
          summary: 'Presses a keyboard key.',
          fields: [
            { name: 'params.key', label: 'Keyboard key', kind: 'string', doc: 'Key name alternative to value.' },
          ],
        },
      ],
    })

    const compoundOuterAction: ScriptActionDefinition = {
      name: 'LoopOuter',
      type: 'control_loop',
      target: '',
      headers: { 'X-Outer': '1' },
      extractors: [{ name: 'outer_ext', source: 'body', type: 'regex', expression: 'a' }],
      control: {
        count: 2,
        steps: [{ name: 'ChildHttp', type: 'http_request', method: 'GET', target: '/child' }],
      },
    }

    // 1. Nested control.steps[].headers in Selected Action JSON (`rootScope: 'action'`) must NOT leak outer `headers`.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={compoundOuterAction}
          dslCursorContext={{
            jsonPath: ['control', 'steps', '[]', 'headers'],
            propertyKey: 'headers',
            stringValue: null,
            templateToken: null,
            scope: 'action',
            rootScope: 'action',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'headers',
            contextKey: 'action|headers||http_request|headers||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const nestedHeadersText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(nestedHeadersText).not.toContain('1 keys')
    expect(nestedHeadersText).not.toContain('Current value')

    // 2. Empty sensitive map (`default_headers: {}`) shows `Not set` rather than `Set (masked)`.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={{ ...sampleScript, config: { ...sampleScript.config, http: { default_headers: {} } } }}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'config', 'http', 'default_headers'],
            propertyKey: 'default_headers',
            stringValue: null,
            templateToken: null,
            scope: 'config',
            rootScope: 'script',
            configPath: 'config.http.default_headers',
            actionTypeHint: null,
            actionFieldPath: null,
            contextKey: 'config|default_headers|config.http.default_headers||||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const emptyMapText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(emptyMapText).toContain('Not set')
    expect(emptyMapText).not.toContain('Set (masked)')

    // 3. Non-secret `params.key` shows its actual value rather than `Set (masked)`.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={{ ...sampleScript, protocol: 'browser' }}
          selectedAction={{ name: 'PressEnter', type: 'browser_press_key', target: '', params: { key: 'Enter' } }}
          focusedActionField="params.key"
          onAskAgent={vi.fn()}
        />,
      )
    })
    const pressKeyText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(pressKeyText).toContain('Enter')
    expect(pressKeyText).not.toContain('Set (masked)')

    // 4. Secret HTTP headers (`headers.X-API-Key`, `headers.Authorization`) mask values while LLM `params.max_tokens` stays visible,
    //    and `focusedActionNested` suppresses outer `selectedAction` values while preserving the nested step type.
    setCachedDslActionCatalog({
      protocols: ['http'],
      common_fields: [],
      actions: [
        {
          type: 'llm_request',
          protocols: ['http'],
          summary: 'LLM inference request.',
          fields: [
            { name: 'params.max_tokens', label: 'Max tokens', kind: 'int', doc: 'Maximum output tokens.' },
          ],
        },
      ],
    })
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'actions', '[]', 'headers', 'X-API-Key'],
            propertyKey: 'X-API-Key',
            stringValue: 'sk-live-secret-123',
            scalarValue: 'sk-live-secret-123',
            templateToken: null,
            scope: 'action',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'headers.X-API-Key',
            contextKey: 'action|X-API-Key||http_request|headers.X-API-Key||redacted:set',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const secretHeaderText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(secretHeaderText).toContain('Set (masked)')
    expect(secretHeaderText).not.toContain('sk-live-secret-123')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{ name: 'LlmStep', type: 'llm_request', target: '/v1/chat', params: { max_tokens: 2048 } }}
          focusedActionField="params.max_tokens"
          onAskAgent={vi.fn()}
        />,
      )
    })
    const llmText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(llmText).toContain('2048')
    expect(llmText).not.toContain('Set (masked)')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{ name: 'OuterLoop', type: 'control_loop', target: '', control: { count: 10, steps: [{ name: 'InnerLoop', type: 'control_loop', target: '', control: { count: 3, steps: [] } }] } }}
          focusedActionField="control.count"
          focusedActionNested
          focusedActionTypeHint="control_loop"
          onAskAgent={vi.fn()}
        />,
      )
    })
    const nestedCtrlText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(nestedCtrlText).toContain('Loop Count')
    expect(nestedCtrlText).toContain('control_loop')
    expect(nestedCtrlText).not.toContain('10')

    // 5. Ordered header_list respects sensitiveHint (secret Authorization masked vs public Accept visible),
    //    draft parameter focus suppresses selectedParameter values, and imported source mapping shows Overview clear CTA.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'actions', '[]', 'header_list', '[]', 'value'],
            propertyKey: 'value',
            stringValue: 'Bearer ordered-secret-abc',
            scalarValue: 'Bearer ordered-secret-abc',
            templateToken: null,
            scope: 'action',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'header_list.value',
            sensitiveHint: true,
            contextKey: 'action|value||http_request|header_list.value||redacted:set',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const orderedSecretText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(orderedSecretText).toContain('Set (masked)')
    expect(orderedSecretText).not.toContain('ordered-secret-abc')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'actions', '[]', 'header_list', '[]', 'value'],
            propertyKey: 'value',
            stringValue: 'application/json',
            scalarValue: 'application/json',
            templateToken: null,
            scope: 'action',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'header_list.value',
            sensitiveHint: false,
            contextKey: 'action|value||http_request|header_list.value||s:application/json',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const orderedAcceptText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(orderedAcceptText).toContain('application/json')
    expect(orderedAcceptText).not.toContain('Set (masked)')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          selectedParameter={{ name: 'existing_param_secret_name', type: 'list', values: ['valA'] }}
          focusedDataField={{ kind: 'parameter', name: 'name', draft: true }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const draftParamText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(draftParamText).toContain('parameter.name')
    expect(draftParamText).toContain('Binds template placeholders matching')
    expect(draftParamText).not.toContain('existing_param_secret_name')

    const clearMappingSpy = vi.fn()
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="imported-metadata"
          script={sampleScript}
          selectedSourceMapping={{
            id: 'map-1',
            source_file: 'Action.c',
            start_line: 12,
            end_line: 15,
            function: 'lr_think_time',
            target_kind: 'action',
            status: 'converted',
            support_mode: 'native',
            target_path: 'actions[0].think_time',
            notes: 'Converted think time.',
          }}
          sourceMappingViewMode="mapping"
          onClearFieldSelection={clearMappingSpy}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const clearMappingBtn = container.querySelector<HTMLButtonElement>('[data-testid="contextual-help-clear-selection"]')
    expect(clearMappingBtn).toBeTruthy()
    act(() => { clearMappingBtn!.click() })
    expect(clearMappingSpy).toHaveBeenCalledTimes(1)

    // 6. Config object_list `config.http.default_header_list[0].value` resolves `config.http.default_header_list`
    //    and keeps secret element values hidden (!isDirect -> count summary only).
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={{
            ...sampleScript,
            config: {
              base_url: 'https://example.com',
              http: {
                default_header_list: [
                  { name: 'Authorization', value: 'Bearer secret-default-hdr' },
                  { name: 'Accept', value: 'application/json' },
                ],
              },
            },
          }}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'config', 'http', 'default_header_list', '[]', 'value'],
            propertyKey: 'value',
            stringValue: 'Bearer secret-default-hdr',
            scalarValue: 'Bearer secret-default-hdr',
            templateToken: null,
            scope: 'config',
            rootScope: 'script',
            configPath: 'config.http.default_header_list.value',
            actionTypeHint: null,
            actionFieldPath: null,
            sensitiveHint: true,
            contextKey: 'config|value|config.http.default_header_list.value||||redacted:set',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const defaultHdrListText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(defaultHdrListText).toContain('config.http.default_header_list')
    expect(defaultHdrListText).toContain('2 items')
    expect(defaultHdrListText).not.toContain('secret-default-hdr')
  })

  it('masks metadata credentials (password, dsn) and uses singular/plural key counts on object previews', () => {
    // Password inside actions[].metadata must render "Set (masked)" rather than raw scalar value.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'actions', '[]', 'metadata', 'password'],
            propertyKey: 'password',
            stringValue: 'secret-meta-pw',
            scalarValue: 'secret-meta-pw',
            templateToken: null,
            scope: 'action',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'metadata.password',
            contextKey: 'action|password||http_request|metadata.password||redacted:set',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const pwCardText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(pwCardText).toContain('Set (masked)')
    expect(pwCardText).not.toContain('secret-meta-pw')

    // DSN inside actions[].metadata must also render "Set (masked)".
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'actions', '[]', 'metadata', 'dsn'],
            propertyKey: 'dsn',
            stringValue: 'postgres://db-secret',
            scalarValue: 'postgres://db-secret',
            templateToken: null,
            scope: 'action',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'metadata.dsn',
            contextKey: 'action|dsn||http_request|metadata.dsn||redacted:set',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const dsnCardText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(dsnCardText).toContain('Set (masked)')
    expect(dsnCardText).not.toContain('db-secret')

    // Nested/dotted metadata secrets render "Set (masked)" while flat non-secret metadata.headers stays visible.
    for (const [jsonPath, actionFieldPath, secretVal] of [
      [['script', 'actions', '[]', 'metadata', 'password', 'raw'], 'metadata.password.raw', 'raw-secret-1'],
      [['script', 'actions', '[]', 'metadata', 'dsn', 'primary'], 'metadata.dsn.primary', 'postgres://secret-2'],
      [['script', 'actions', '[]', 'metadata', 'password.v1'], 'metadata.password.v1', 'dotted-secret-3'],
      [['script', 'actions', '[]', 'metadata', 'auth', 'raw'], 'metadata.auth.raw', 'Bearer raw-4'],
      [['script', 'actions', '[]', 'metadata', 'headers', 'nested', 'password'], 'metadata.headers.nested.password', 'nested-hdr-pw-5'],
      [['script', 'actions', '[]', 'headers', 'nested', 'password'], 'headers.nested.password', 'direct-hdr-nested-pw-6'],
      [['script', 'actions', '[]', 'headers', 'password'], 'headers.password', 'direct-hdr-pw-7'],
      [['script', 'actions', '[]', 'params', 'headers', 'nested', 'password'], 'params.headers.nested.password', 'params-hdr-nested-pw-8'],
      [['script', 'actions', '[]', 'params', 'password.v1'], 'params.password.v1', 'params-dotted-pw-9'],
      [['script', 'actions', '[]', 'params', 'password', 'raw'], 'params.password.raw', 'params-nested-pw-10'],
      [['script', 'actions', '[]', 'auth', 'raw'], 'auth.raw', 'auth-raw-11'],
      [['script', 'actions', '[]', 'metadata', 'password', 'metadata', 'raw'], 'metadata.password.metadata.raw', 'double-meta-pw-12'],
      [['script', 'actions', '[]', 'metadata', 'password', 'max_tokens'], 'metadata.password.max_tokens', 'pw-max-tok-13'],
      [['script', 'actions', '[]', 'metadata', 'api', 'key', 'headers', 'Accept'], 'metadata.api.key.headers.Accept', 'api-key-accept-14'],
      [['script', 'actions', '[]', 'headers', 'nested', 'X-Functions-Key'], 'headers.nested.X-Functions-Key', 'fn-nested-15'],
      [['script', 'actions', '[]', 'metadata', 'headers', 'nested', 'Ocp-Apim-Subscription-Key'], 'metadata.headers.nested.Ocp-Apim-Subscription-Key', 'apim-nested-16'],
      [['script', 'actions', '[]', 'header_list', '[]', 'value', 'nested'], 'header_list.value.nested', 'hl-nested-obj-17'],
    ] as [string[], string, string][]) {
      act(() => {
        root.render(
          <ScriptContextualHelpPanel
            surface="source"
            script={sampleScript}
            selectedAction={null}
            dslCursorContext={{
              jsonPath,
              propertyKey: jsonPath[jsonPath.length - 1],
              stringValue: secretVal,
              scalarValue: secretVal,
              templateToken: null,
              scope: 'action',
              rootScope: 'script',
              configPath: null,
              actionTypeHint: 'http_request',
              actionFieldPath,
              contextKey: `action|${actionFieldPath}|redacted:set`,
            }}
            onAskAgent={vi.fn()}
          />,
        )
      })
      const maskedCard = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
      expect(maskedCard).toContain('Set (masked)')
      expect(maskedCard).not.toContain(secretVal)
    }

    // Long (>258 char) scalar value omitted from AST slice still masks selectedAction fallback via sensitiveHint.
    const veryLongSecret = `secret-prefix-${'z'.repeat(260)}`
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={{ ...sampleScript.actions[0], headers: { nested: { 'X-Functions-Key': veryLongSecret } } as unknown as Record<string, string> }}
          dslCursorContext={{
            jsonPath: ['headers', 'nested', 'X-Functions-Key'],
            propertyKey: 'X-Functions-Key',
            stringValue: null,
            templateToken: null,
            scope: 'action',
            rootScope: 'action',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'headers.nested.X-Functions-Key',
            sensitiveHint: true,
            contextKey: 'action|X-Functions-Key||http_request|headers.nested.X-Functions-Key||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const longMaskedCard = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(longMaskedCard).toContain('Set (masked)')
    expect(longMaskedCard).not.toContain('secret-prefix-')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={null}
          dslCursorContext={{
            jsonPath: ['script', 'actions', '[]', 'metadata', 'headers', 'Accept'],
            propertyKey: 'Accept',
            stringValue: 'application/json',
            scalarValue: 'application/json',
            templateToken: null,
            scope: 'action',
            rootScope: 'script',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'metadata.headers.Accept',
            contextKey: 'action|Accept|s:application/json',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('application/json')

    // Object previews show "1 key" for single-entry objects and "2 keys" for two-entry objects.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{ ...sampleScript.actions[0], metadata: { transaction: 'Login' } }}
          focusedActionField="metadata"
          onAskAgent={vi.fn()}
        />,
      )
    })
    const singleKeyText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(singleKeyText).toContain('1 key')
    expect(singleKeyText).not.toContain('1 keys')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="action-list"
          script={sampleScript}
          selectedAction={{ ...sampleScript.actions[0], metadata: { transaction: 'Login', tag: 'smoke' } }}
          focusedActionField="metadata"
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent).toContain('2 keys')

    // Round-19 Finding 1: browser scripts in Debug (surface="browser-replay") render replay diagnosis and selectedAction before falling back to overview.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="browser-replay"
          script={{ ...sampleScript, protocol: 'browser' }}
          replayEvent={{
            phase: 'action',
            action_name: 'ClickCheckout',
            action_type: 'browser_click',
            target: '#checkout',
            success: false,
            started_at: '2026-11-18T00:00:00Z',
            completed_at: '2026-11-18T00:00:01Z',
            duration_ms: 120,
            diagnosis: {
              category: 'selector_timeout',
              severity: 'error',
              cause: 'Button #checkout was not visible.',
              action: 'Wait for networkidle before clicking.',
            },
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-diagnosis"]')?.textContent).toContain('Button #checkout was not visible.')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="browser-replay"
          script={{ ...sampleScript, protocol: 'browser' }}
          replayEvent={null}
          selectedAction={{ name: 'NavigateHome', type: 'browser_navigate', target: 'https://shop.internal' }}
          selectedActionPath="actions[0]"
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('NavigateHome')
    expect(container.textContent).toContain('browser_navigate')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="browser-replay"
          script={{ ...sampleScript, protocol: 'browser' }}
          replayEvent={null}
          selectedAction={null}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent).toContain('Browser Replay')
    expect(container.textContent).toContain('Chromium replay traces')

    // Round-19 Finding 2: nested headers under a SensitiveHeader ancestor mask even in Selected Action JSON fallback.
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={{
            ...sampleScript.actions[0],
            headers: { 'X-Functions-Key': { headers: { Accept: 'subhdr-fn-secret' } } } as unknown as Record<string, string>,
          }}
          dslCursorContext={{
            jsonPath: ['headers', 'X-Functions-Key', 'headers', 'Accept'],
            propertyKey: 'Accept',
            stringValue: null,
            templateToken: null,
            scope: 'action',
            rootScope: 'action',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'headers.X-Functions-Key.headers.Accept',
            sensitiveHint: true,
            contextKey: 'action|Accept||http_request|headers.X-Functions-Key.headers.Accept||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const subhdrText = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(subhdrText).toContain('Set (masked)')
    expect(subhdrText).not.toContain('subhdr-fn-secret')

    // Round-19 Finding 4: prototype keys in metadata/params never leak [native code] functions via readActionFieldValue.
    for (const protoKey of ['toString', 'constructor'] as const) {
      act(() => {
        root.render(
          <ScriptContextualHelpPanel
            surface="source"
            script={sampleScript}
            selectedAction={{ ...sampleScript.actions[0], metadata: { transaction: 'Login' }, params: { count: 1 } }}
            dslCursorContext={{
              jsonPath: ['metadata', protoKey],
              propertyKey: protoKey,
              stringValue: null,
              templateToken: null,
              scope: 'action',
              rootScope: 'action',
              configPath: null,
              actionTypeHint: 'http_request',
              actionFieldPath: `metadata.${protoKey}`,
              contextKey: `action|${protoKey}||http_request|metadata.${protoKey}||`,
            }}
            onAskAgent={vi.fn()}
          />,
        )
      })
      const protoCard = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
      expect(protoCard).toContain('Not set')
      expect(protoCard).not.toContain('native code')
      expect(protoCard).not.toContain('function')
    }

    // Round-20 Finding 1: Object.prototype type names on a parameter do not crash type_options lookup or hide options.
    for (const protoType of ['constructor', 'hasOwnProperty', 'toString'] as const) {
      act(() => {
        root.render(
          <ScriptContextualHelpPanel
            surface="parameter-data"
            script={sampleScript}
            dataWorkspaceSection="parameters"
            selectedParameter={{ name: 'bad', type: protoType }}
            focusedDataField={{ kind: 'parameter', name: 'selection' }}
            onAskAgent={vi.fn()}
          />,
        )
      })
      const optionsText = container.querySelector('[data-testid="contextual-help-options"]')?.textContent ?? ''
      expect(optionsText).toContain('sequential')
      expect(optionsText).toContain('unique')
    }

    // Round-20 Finding 2: array-nested >258-char header_list / body_multipart values omit false Current value: Not set,
    // while dotted keys in Selected Action JSON (headers['X-Session.v1']) resolve accurately via jsonPath.
    const longSecretVal = `top-secret-${'x'.repeat(270)}`
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={{
            ...sampleScript.actions[0],
            header_list: [{ name: 'Authorization', value: longSecretVal }],
          } as unknown as ScriptActionDefinition}
          dslCursorContext={{
            jsonPath: ['header_list', '[]', 'value'],
            propertyKey: 'value',
            stringValue: null,
            templateToken: null,
            scope: 'action',
            rootScope: 'action',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'header_list.value',
            sensitiveHint: true,
            contextKey: 'action|value||http_request|header_list.value||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const hlLongCard = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(hlLongCard).not.toContain('Current valueNot set')
    expect(hlLongCard).not.toContain('top-secret-')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={{
            ...sampleScript.actions[0],
            body_multipart: { parts: [{ name: 'payload', value: 'z'.repeat(270) }] },
          } as unknown as ScriptActionDefinition}
          dslCursorContext={{
            jsonPath: ['body_multipart', 'parts', '[]', 'value'],
            propertyKey: 'value',
            stringValue: null,
            templateToken: null,
            scope: 'action',
            rootScope: 'action',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'body_multipart.parts.value',
            contextKey: 'action|value||http_request|body_multipart.parts.value||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? '').not.toContain('Current valueNot set')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="source"
          script={sampleScript}
          selectedAction={{
            ...sampleScript.actions[0],
            headers: { 'X-Session.v1': longSecretVal },
          }}
          dslCursorContext={{
            jsonPath: ['headers', 'X-Session.v1'],
            propertyKey: 'X-Session.v1',
            stringValue: null,
            templateToken: null,
            scope: 'action',
            rootScope: 'action',
            configPath: null,
            actionTypeHint: 'http_request',
            actionFieldPath: 'headers.X-Session.v1',
            sensitiveHint: true,
            contextKey: 'action|X-Session.v1||http_request|headers.X-Session.v1||',
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const dottedLongCard = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(dottedLongCard).toContain('Set (masked)')
    expect(dottedLongCard).not.toContain('Not set')
    expect(dottedLongCard).not.toContain('top-secret-')
  })

  it('narrows type_options strictly without leaking generic option_notes and canonicalizes parameter type casing', () => {
    const renderParamField = (
      param: { name: string; type: string; [key: string]: unknown },
      fieldName: string,
    ): string => {
      act(() => {
        root.render(
          <ScriptContextualHelpPanel
            surface="parameter-data"
            script={sampleScript}
            dataWorkspaceSection="parameters"
            selectedParameter={param}
            focusedDataField={{ kind: 'parameter', name: fieldName }}
            onAskAgent={vi.fn()}
          />,
        )
      })
      return container.querySelector('[data-testid="contextual-help-options"]')?.textContent ?? ''
    }

    const counterSelection = renderParamField({ name: 'seq', type: 'counter', selection: 'sequential' }, 'selection')
    expect(counterSelection).toContain('sequential')
    expect(counterSelection).toContain('unique')
    expect(counterSelection).not.toContain('random')

    const timeDialect = renderParamField({ name: 'tod', type: 'time' }, 'format_dialect')
    expect(timeDialect).toContain('loadrunner_strftime')
    expect(timeDialect).not.toContain('java_simple_date_format')

    const dateTimeDialect = renderParamField({ name: 'dt', type: 'date_time' }, 'format_dialect')
    expect(dateTimeDialect).toContain('loadrunner_strftime')
    expect(dateTimeDialect).toContain('java_simple_date_format')

    const tsFormat = renderParamField({ name: 'ts', type: 'Timestamp' }, 'format')
    expect(tsFormat).toContain('unix')
    expect(tsFormat).toContain('iso8601')

    const uuidFormat = renderParamField({ name: 'id', type: 'UUID' }, 'format')
    expect(uuidFormat).toContain('uppercase')

    const casedCounterSelection = renderParamField({ name: 'seq2', type: 'Counter' }, 'selection')
    expect(casedCounterSelection).toContain('sequential')
    expect(casedCounterSelection).toContain('unique')
    expect(casedCounterSelection).not.toContain('random')

    renderParamField({ name: 'seq3', type: 'Counter' }, 'type')
    const currentOpt = container.querySelector('[data-testid="contextual-help-options"] [data-current="true"]')?.textContent ?? ''
    expect(currentOpt).toContain('counter')
  })

  it('describes live data_pool dataset execution behavior accurately for bound and unbound links', () => {
    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={{
            name: 'customers',
            type: 'data_pool',
            pool_id: 'pool-1',
            pool_name: 'Customer Accounts',
            columns: ['email', 'tier'],
            strategy: 'unique',
            first_row_header: false,
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const boundText = container.textContent ?? ''
    expect(boundText).toContain('Data pool link')
    expect(boundText).toContain('Customer Accounts')
    expect(boundText).toContain('Test creation snapshots active rows and replay reads initial active rows')
    expect(boundText).not.toContain('Runs cannot read links yet')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={{
            name: 'customers',
            type: 'data_pool',
            pool_id: '',
            strategy: 'sequential',
            first_row_header: false,
          }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    expect(container.textContent ?? '').toContain('Unbound (select a data pool)')

    act(() => {
      root.render(
        <ScriptContextualHelpPanel
          surface="parameter-data"
          script={sampleScript}
          dataWorkspaceSection="datasets"
          selectedDataSource={{
            name: 'customers',
            type: 'data_pool',
            pool_id: 'pool-1',
            pool_name: 'Customer Accounts',
            columns: ['email', 'tier'],
            strategy: 'unique',
            first_row_header: false,
          }}
          focusedDataField={{ kind: 'data_source', name: 'strategy' }}
          onAskAgent={vi.fn()}
        />,
      )
    })
    const strategyCard = container.querySelector('[data-testid="contextual-help-focused-item"]')?.textContent ?? ''
    expect(strategyCard).toContain('data_source.strategy')
    const activeChoice = container.querySelector('[data-testid="contextual-help-options"] [data-current="true"]')?.textContent ?? ''
    expect(activeChoice).toContain('unique')
  })
})
