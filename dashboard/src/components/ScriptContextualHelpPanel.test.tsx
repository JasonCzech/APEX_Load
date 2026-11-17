// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { LIVE_TABLE_SPEC } from './catalogActionFormFixture'
import { setCachedDslActionCatalog } from './dslActionCatalog'
import { ScriptContextualHelpPanel } from './ScriptContextualHelpPanel'
import type { ScriptDefinition } from '../types/scripts'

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
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    setCachedDslActionCatalog(null)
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
})
