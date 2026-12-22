// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { AuthorInsertDialog, type InsertSharedData } from './AuthorInsertDialog'
import { buildInitialActionDraft } from './authorExperience'
import fixture from './catalogActionFormFixture.json'
import { setCachedDslActionCatalog, type DslActionCatalog, type DslCatalogAction } from './dslActionCatalog'
import type { DataAliasUsage } from './scriptDataUsageModel'
import * as apiClient from '../hooks/apiClient'

let container: HTMLDivElement
let root: Root
const usage: DataAliasUsage[] = [{ alias: 'orders', columns: ['id'], operations: ['read'], nativeOperations: [], mutates: false, kinds: [], readsEachIteration: false, suppliedByScript: false, steps: [] }]
const sharedData: InsertSharedData = {
  usage,
  context: alias => ({ alias, columns: ['id'], taken: new Set(['row', 'orders']), names: new Set(), earlier: { record_id: [], record_version: [], lease: [] }, variables: new Set() }),
}

const fullCatalog: DslActionCatalog = {
  protocols: ['appium', 'browser', 'database', 'eventhubs', 'grpc', 'http', 'java_http', 'java_vuser', 'jms', 'kafka', 'network', 'sap_gui', 'soap', 'websocket'],
  common_fields: [],
  actions: [
    { type: 'GET', protocols: ['http', 'soap', 'java_http'], summary: 'HTTP GET request.', fields: [{ name: 'target', kind: 'string', required: true }] },
    { type: 'POST', protocols: ['http', 'soap', 'java_http'], summary: 'HTTP POST request.', fields: [{ name: 'target', kind: 'string', required: true }] },
    { type: 'http_sequence', protocols: ['http'], summary: 'Composite HTTP step.', fields: [{ name: 'params.requests', kind: 'array', required: true }] },
    { type: 'http_oauth2_token', protocols: ['http'], summary: 'Fetch an OAuth2 token.', fields: [{ name: 'params.token_url', kind: 'string', required: true }] },
    { type: 'llm_request', protocols: ['http'], summary: 'LLM inference request.', fields: [{ name: 'target', kind: 'string', required: true }] },
    { type: 'ws_connect', protocols: ['websocket', 'http'], summary: 'Opens the WebSocket connection.', fields: [{ name: 'target', kind: 'string', required: true }] },
    { type: 'ws_on_message', protocols: ['websocket', 'http'], summary: 'Registers message callbacks.', fields: [{ name: 'control', kind: 'object', required: true }] },
    { type: 'browser_navigate', protocols: ['browser'], summary: 'Navigate to URL.', fields: [{ name: 'target', kind: 'string' }, { name: 'selector', kind: 'string' }], require_one_of: [['target', 'selector']] },
    { type: 'grpc_unary', protocols: ['grpc'], summary: 'Unary gRPC call.', fields: [{ name: 'target', kind: 'string', required: true }] },
    { type: 'db_query', protocols: ['database'], summary: 'Run SQL query.', fields: [{ name: 'target', kind: 'string' }, { name: 'body', kind: 'string' }], require_one_of: [['target', 'body', 'body_file']] },
    { type: 'network_health', protocols: ['network'], summary: 'Check endpoint health.', fields: [{ name: 'target', kind: 'string' }] },
    { type: 'jms_publish', protocols: ['jms'], summary: 'Publish JMS message.', fields: [{ name: 'target', kind: 'string' }] },
    { type: 'kafka_produce', protocols: ['kafka'], summary: 'Produces a record to a topic.', fields: [{ name: 'target', kind: 'string' }, { name: 'params.topic', kind: 'string' }] },
    { type: 'eventhubs_produce', protocols: ['eventhubs'], summary: 'Publishes an event.', fields: [{ name: 'target', kind: 'string' }] },
    { type: 'appium_tap', protocols: ['appium'], summary: 'Taps an element.', fields: [{ name: 'target', kind: 'string', required: true }] },
    { type: 'java_vuser_run', protocols: ['java_vuser'], summary: 'Runs a Java Vuser lifecycle.', execution_posture: 'external_runner_required', execution_note: 'Requires a governed JVM sidecar runner.', fields: [{ name: 'target', kind: 'string', required: true }] },
    { type: 'sapgui_connect', protocols: ['sap_gui'], summary: 'Connects to SAP GUI.', execution_posture: 'external_runner_required', execution_note: 'Requires a qualified Windows SAP GUI runner.', fields: [{ name: 'target', kind: 'string' }] },
    { type: 'control_loop', protocols: ['*'], summary: 'Loop block.', fields: [{ name: 'control', kind: 'object', required: true }] },
    { type: 'control_if', protocols: ['*'], summary: 'If block.', fields: [{ name: 'control', kind: 'object', required: true }] },
    { type: 'control_switch', protocols: ['*'], summary: 'Switch block.', fields: [{ name: 'control', kind: 'object', required: true }] },
    { type: 'control_parallel', protocols: ['*'], summary: 'Parallel block.', fields: [{ name: 'control', kind: 'object', required: true }] },
    { type: 'rendezvous', protocols: ['*'], summary: 'Synchronization barrier.', fields: [] },
    { type: 'http_async_start', protocols: ['*'], effective_protocols: ['http'], summary: 'Start async HTTP.', fields: [] },
    { type: 'http_async_stop', protocols: ['*'], effective_protocols: ['http'], summary: 'Stop async HTTP.', fields: [] },
    { type: 'http_sync', protocols: ['*'], effective_protocols: ['http'], summary: 'Wait for variable.', fields: [] },
    { type: 'source_verification', protocols: ['*'], effective_protocols: ['http', 'soap'], summary: 'Positional check.', fields: [] },
    { type: 'cookie_clear', protocols: ['*'], effective_protocols: ['http', 'soap', 'java_http'], summary: 'Clear cookies.', fields: [] },
    { type: 'cookie_set', protocols: ['*'], effective_protocols: ['http', 'soap'], summary: 'Set cookie.', fields: [{ name: 'params.name', kind: 'string', required: true }] },
    { type: 'native_javascript', protocols: ['*'], execution_posture: 'supported', execution_note: 'Requires native_javascript_v1 on the execution host.', summary: 'Execute JS.', fields: [{ name: 'params.source', kind: 'string', required: true }] },
    { type: 'source_message', protocols: ['*'], summary: 'Log message.', fields: [] },
    { type: 'custom_call', protocols: ['*'], summary: 'Custom C call.', fields: [] },
    fixture as unknown as DslCatalogAction,
  ],
}

beforeEach(() => {
  setCachedDslActionCatalog({ protocols: ['http'], common_fields: [], actions: [{ type: 'GET', protocols: ['http'], summary: 'A GET request', fields: [{ name: 'target', kind: 'string', required: true }] }, fixture as unknown as DslCatalogAction] })
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})
afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
  setCachedDslActionCatalog(null)
  vi.restoreAllMocks()
})

async function render(handlers: { onInsert?: () => void; onInsertMany?: () => void } = {}) {
  await act(async () => root.render(<AuthorInsertDialog protocol="http" seed={{ name: 'Action_1', type: 'GET', target: '' }} phase="action" position="end" canInsertInside={false}
    onPlan={() => undefined} onInsert={handlers.onInsert || vi.fn()} onInsertMany={handlers.onInsertMany || vi.fn()} onClose={() => undefined} library={null} sharedData={sharedData} />))
}
const dialog = () => document.body.querySelector('[role="dialog"]')!
const select = async (value: string) => {
  const type = dialog().querySelector<HTMLSelectElement>('select[aria-label="Action type"]')!
  await act(async () => { type.value = value; type.dispatchEvent(new Event('change', { bubbles: true })) })
}
const field = (name: string) => [...dialog().querySelectorAll('label')].find(label => label.textContent?.startsWith(name))!.querySelector('input')!
const type = async (input: HTMLInputElement, value: string) => act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value); input.dispatchEvent(new Event('input', { bubbles: true })) })
const click = async (name: string) => act(async () => [...dialog().querySelectorAll('button')].find(button => button.textContent === name)!.click())

describe('AuthorInsertDialog shared data', () => {
  it('lists table operations as plain verbs, marking the table kind each needs', async () => {
    await render()
    const groups = [...dialog().querySelectorAll('optgroup')].map(group => group.label)
    expect(groups).toEqual(['HTTP requests', 'Shared data: workflows', 'Shared data: read', 'Shared data: change', 'Shared data: take work', 'Shared data: columns'])
    const labels = [...dialog().querySelectorAll('option')].map(option => option.textContent)
    expect(labels).toContain('Lease a row (needs a work queue table)')
    expect(labels).toContain('Lease, process, acknowledge (needs a work queue table)')
    expect(labels).not.toContain('Live table')
  })

  it('inserts an operation with its name, a free result prefix and safe defaults', async () => {
    const onInsert = vi.fn()
    await render({ onInsert })
    await select('live_table:read')
    expect(dialog().textContent).toContain('Most scripts need no table steps')
    expect(field('Action name').value).toBe('Read a row by ID or position (orders)')
    expect(field('Save results as').value).toBe('row_2')
    await type(field('Save results as'), 'orders')
    await click('Insert action')
    expect(dialog().querySelector('[role="alert"]')!.textContent).toBe('Another step or data source already uses the name orders. Choose another.')
    await type(field('Save results as'), 'order_row')
    await click('Insert action')
    expect(onInsert).toHaveBeenCalledWith({ name: 'Read a row by ID or position (orders)', type: 'live_table', target: '', params: { alias: 'orders', operation: 'read', result_prefix: 'order_row', position: 1, on_empty: 'error' } })
  })

  it('inserts a linked template, saying which kind of table it needs', async () => {
    const onInsertMany = vi.fn()
    await render({ onInsertMany })
    await select('template:lease_ack')
    expect(dialog().textContent).toContain('Needs a work queue table.')
    await type(field('Table alias'), 'orders ')
    expect(dialog().textContent).toContain('Inserts 3 steps: Lease a row from orders, When a row was leased, Acknowledge the leased row. Your own steps go before “Acknowledge the leased row”.')
    await type(field('Table alias'), '1bad')
    await click('Insert 3 steps')
    expect(dialog().querySelector('[role="alert"]')!.textContent).toContain('Enter the table alias')
    await type(field('Table alias'), 'jobs')
    await click('Insert 3 steps')
    const [actions, label, spot] = onInsertMany.mock.lastCall!
    expect([label, spot]).toEqual(['Lease, process, acknowledge', { name: 'Acknowledge the leased row', position: 'before' }])
    expect(actions[0].params.alias).toBe('jobs')
    expect(actions[1].control.steps[0].params.alias).toBe('jobs')
  })

  it('delegates focus restoration strictly to shouldRestoreFocus without latching on failed submit', async () => {
    const restoreSpy = vi.fn(() => true)
    const onClose = vi.fn()
    const opener = document.createElement('button')
    opener.textContent = 'Opener'
    document.body.appendChild(opener)
    opener.focus()
    try {
      await act(async () => {
        root.render(
          <AuthorInsertDialog
            protocol="http"
            seed={{ name: 'Step', type: 'GET', target: '/' }}
            phase="action"
            position="end"
            canInsertInside={false}
            onPlan={vi.fn()}
            onInsert={vi.fn()}
            onInsertMany={vi.fn()}
            onClose={onClose}
            shouldRestoreFocus={restoreSpy}
            library={null}
          />,
        )
      })
      await type(field('Action name'), 'Warm')
      await click('Insert action')
      await click('Cancel')
      expect(onClose).toHaveBeenCalledTimes(1)
      act(() => root.render(<div />))
      expect(restoreSpy).toHaveBeenCalled()
      expect(document.activeElement).toBe(opener)
    } finally {
      opener.remove()
    }
  })
})

describe('AuthorInsertDialog protocol coverage, scaffolds, and UX', () => {
  beforeEach(() => setCachedDslActionCatalog(fullCatalog))

  it('groups primary protocol actions first, moves custom_call to imported markers, and omits invalid engine actions', async () => {
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="kafka"
          seed={{ name: 'Action_1', type: 'GET', target: '' }}
          phase="action"
          position="end"
          canInsertInside={false}
          onPlan={vi.fn()}
          onInsert={vi.fn()}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    const groups = [...dialog().querySelectorAll('optgroup')].map(group => group.label)
    expect(groups).toEqual(['Kafka actions', 'Flow control', 'Session and utilities', 'Imported source markers (advanced)'])
    // Stale HTTP seed should reconcile onto kafka_produce automatically.
    expect(dialog().querySelector<HTMLSelectElement>('select[aria-label="Action type"]')!.value).toBe('kafka_produce')
    const optionValues = [...dialog().querySelectorAll('option')].map(opt => opt.value)
    expect(optionValues).not.toContain('http_async_start')
    expect(optionValues).not.toContain('cookie_clear')
    expect(optionValues).not.toContain('source_verification')
    const importedOptions = [...dialog().querySelector('optgroup[label="Imported source markers (advanced)"]')!.querySelectorAll('option')].map(opt => opt.value)
    expect(importedOptions).toContain('custom_call')
    expect(importedOptions).toContain('source_message')
  })

  it('hides Target when unaccepted and marks one-of Target as optional with a hint', async () => {
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="database"
          seed={{ name: 'Action_1', type: 'db_query', target: '' }}
          phase="action"
          position="end"
          canInsertInside={false}
          onPlan={vi.fn()}
          onInsert={vi.fn()}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    expect(dialog().textContent).toContain('Target (optional)')
    expect(dialog().textContent).toContain('body or body_file')
    await select('rendezvous')
    expect(dialog().querySelector('input[name="target"]')).toBeNull()
    expect(dialog().textContent).toContain('Block names appear in the outline and debugger.')
  })

  it('shows execution_note for sap_gui, java_vuser, and native_javascript and legacy advisory for https', async () => {
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="java_vuser"
          seed={{ name: 'Action_1', type: 'java_vuser_run', target: 'Actions' }}
          phase="action"
          position="end"
          canInsertInside={false}
          onPlan={vi.fn()}
          onInsert={vi.fn()}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    expect(dialog().textContent).toContain('Requires a governed JVM sidecar runner.')
    await select('native_javascript')
    expect(dialog().textContent).toContain('Requires native_javascript_v1 on the execution host.')

    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="https"
          seed={{ name: 'Action_1', type: 'GET', target: '' }}
          phase="action"
          position="end"
          canInsertInside={false}
          onPlan={vi.fn()}
          onInsert={vi.fn()}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    expect(dialog().textContent).toContain('not a runnable protocol')
    expect([...dialog().querySelectorAll('option')].map(o => o.value)).toContain('GET')
  })

  it('builds structurally complete scaffolds for container and complex actions', () => {
    const seed = { name: 'Action_1', type: 'GET', target: '' }
    expect(buildInitialActionDraft('control_switch', seed).control?.cases).toHaveLength(1)
    expect(buildInitialActionDraft('control_switch', seed).control?.default).toEqual([])
    expect(buildInitialActionDraft('control_parallel', seed).control?.branches).toHaveLength(2)
    expect(buildInitialActionDraft('ws_on_message', seed).control?.steps).toEqual([])
    expect(buildInitialActionDraft('http_sequence', seed).params?.requests).toHaveLength(1)
    expect(buildInitialActionDraft('http_async_start', seed).params?.request).toBeTruthy()
    expect(buildInitialActionDraft('http_oauth2_token', seed).params?.grant_type).toBe('client_credentials')
    expect(buildInitialActionDraft('native_javascript', seed).params?.source).toBe('return {};')
    expect(buildInitialActionDraft('cookie_set', seed).params).toEqual({ name: '', value: '' })
    expect(buildInitialActionDraft('rendezvous', seed).params).toBeUndefined()
    expect(buildInitialActionDraft('POST', seed, { type: 'POST', protocols: ['http'] }).think_time_after).toBe(true)
    expect(buildInitialActionDraft('rendezvous', seed, { type: 'rendezvous', protocols: ['*'] }).think_time_after).toBeUndefined()
  })

  it('matches humanized names in search, preserves typed Target, and selects first match on Enter without submitting', async () => {
    const onInsert = vi.fn()
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="http"
          seed={{ name: 'Action_1', type: 'GET', target: '' }}
          phase="action"
          position="end"
          canInsertInside={false}
          onPlan={vi.fn()}
          onInsert={onInsert}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    await type(field('Target'), '/orders')
    const search = field('Find action type')
    await type(search, 'http sequence')
    // Typing in search must NOT wipe Target or change selection automatically.
    expect(dialog().querySelector<HTMLSelectElement>('select[aria-label="Action type"]')!.value).toBe('GET')
    expect(field('Target').value).toBe('/orders')
    expect(dialog().textContent).toContain('1 matching action type.')
    await act(async () => {
      search.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    })
    expect(onInsert).not.toHaveBeenCalled()
    expect(dialog().querySelector<HTMLSelectElement>('select[aria-label="Action type"]')!.value).toBe('http_sequence')
  })

  it('supports multi-branch inside slot selection and rejects incompatible slot types', async () => {
    const onInsideSlotChange = vi.fn()
    const onInsert = vi.fn()
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="http"
          seed={{ name: 'Action_1', type: 'GET', target: '' }}
          phase="action"
          position="inside"
          anchorLabel="Actions › Check"
          canInsertInside
          insideSlots={[{ value: 'then', label: 'Then branch' }, { value: 'else', label: 'Else branch' }]}
          insideSlot="else"
          onInsideSlotChange={onInsideSlotChange}
          slotError={actionType => actionType === 'rendezvous' ? 'Rendezvous is not permitted inside a parallel branch.' : null}
          onPlan={vi.fn()}
          onInsert={onInsert}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    const slotSelect = dialog().querySelector<HTMLSelectElement>('select[aria-label="Branch or slot"]')!
    expect(slotSelect.value).toBe('else')
    expect(dialog().textContent).toContain('Insert inside Actions › Check (Else branch).')
    await act(async () => {
      slotSelect.value = 'then'
      slotSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(onInsideSlotChange).toHaveBeenCalledWith('then')
    await select('rendezvous')
    await type(field('Action name'), 'Barrier')
    await click('Insert action')
    expect(dialog().querySelector('[role="alert"]')!.textContent).toContain('Rendezvous is not permitted')
    expect(onInsert).not.toHaveBeenCalled()
  })

  it('shows failure state and retry when the action catalog request fails', async () => {
    setCachedDslActionCatalog(null)
    const requestSpy = vi.spyOn(apiClient, 'request').mockRejectedValueOnce(new Error('offline'))
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="http"
          seed={{ name: 'Action_1', type: 'GET', target: '' }}
          phase="action"
          position="end"
          canInsertInside={false}
          onPlan={vi.fn()}
          onInsert={vi.fn()}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    expect(dialog().textContent).toContain('Could not load the action catalog')
    // While the catalog is unavailable, HTTP fallback still shows a required Target input.
    expect(dialog().querySelector('input[name="target"]')).not.toBeNull()
    expect(dialog().textContent).toContain('Target (required)')
    requestSpy.mockResolvedValueOnce(fullCatalog)
    await click('Retry')
    expect(dialog().textContent).not.toContain('Could not load the action catalog')
    expect([...dialog().querySelectorAll('option')].map(o => o.value)).toContain('http_sequence')
  })

  it('reconciles stale placement to end of phase and submits cleanly when anchorLabel disappears', async () => {
    const onPlan = vi.fn()
    const onInsert = vi.fn()
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="http"
          seed={{ name: 'Action_1', type: 'GET', target: '/ok' }}
          phase="action"
          position="after"
          anchorLabel={undefined}
          canInsertInside={false}
          onPlan={onPlan}
          onInsert={onInsert}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    expect(onPlan).toHaveBeenCalledWith('action', 'end')
    expect(dialog().textContent).toContain('Insert at the end of Actions.')
    expect(dialog().textContent).not.toContain('undefined')
    expect(dialog().querySelector<HTMLSelectElement>('select[aria-label="Placement"]')!.value).toBe('end')
    await type(field('Action name'), 'Recovered')
    await click('Insert action')
    expect(onInsert).toHaveBeenCalledTimes(1)
  })

  it('reconciles position=inside to end when anchor has no container slots and rejects incompatible shared-data templates via slotActionError', async () => {
    const onPlan = vi.fn()
    const onInsertMany = vi.fn()
    const slotActionError = vi.fn((action: { type: string }) => action.type === 'live_table' ? 'Not allowed in sequence.' : null)
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="http"
          seed={{ name: 'Action_1', type: 'GET', target: '/ok' }}
          phase="action"
          position="inside"
          anchorLabel="Actions › Leaf"
          canInsertInside={false}
          insideSlots={[]}
          slotActionError={slotActionError}
          onPlan={onPlan}
          onInsert={vi.fn()}
          onInsertMany={onInsertMany}
          onClose={vi.fn()}
          sharedData={sharedData}
          library={null}
        />,
      )
    })
    expect(onPlan).toHaveBeenCalledWith('action', 'end')
    expect(dialog().textContent).toContain('Insert at the end of Actions.')
    await select('template:lease_ack')
    await type(field('Table alias'), 'jobs')
    await click('Insert 3 steps')
    expect(dialog().querySelector('[role="alert"]')!.textContent).toBe('Not allowed in sequence.')
    expect(onInsertMany).not.toHaveBeenCalled()
  })

  it('clears displayed validation errors when editing Action name, Target, or Save results as', async () => {
    const onClearExternalError = vi.fn()
    const renderWithExternal = async (ext: string) => {
      await act(async () => {
        root.render(
          <AuthorInsertDialog
            protocol="http"
            seed={{ name: '', type: 'GET', target: '' }}
            phase="action"
            position="end"
            anchorLabel=""
            canInsertInside={false}
            onPlan={vi.fn()}
            onInsert={vi.fn()}
            onInsertMany={vi.fn()}
            onClose={vi.fn()}
            externalError={ext}
            onClearExternalError={() => { onClearExternalError(); void renderWithExternal('') }}
            sharedData={sharedData}
            library={null}
          />,
        )
      })
    }
    await renderWithExternal('Server rejected placement.')
    expect(dialog().querySelector('[role="alert"]')?.textContent).toBe('Server rejected placement.')
    await type(field('Action name'), 'Fetch orders')
    expect(onClearExternalError).toHaveBeenCalledTimes(1)
    expect(dialog().querySelector('[role="alert"]')).toBeNull()

    await click('Insert action')
    expect(dialog().querySelector('[role="alert"]')?.textContent).toContain('Enter a target')
    await type(field('Target (required)'), '/orders')
    expect(dialog().querySelector('[role="alert"]')).toBeNull()

    await select('live_table:read')
    await type(field('Action name'), '   ')
    await click('Insert action')
    expect(dialog().querySelector('[role="alert"]')?.textContent).toBe('Give the action a name.')
    await type(field('Action name'), 'Read orders')
    expect(dialog().querySelector('[role="alert"]')).toBeNull()

    await type(field('Table alias'), 'jobs')
    await type(field('Save results as'), '1bad')
    await click('Insert action')
    expect(dialog().querySelector('[role="alert"]')?.textContent).toContain('Name where the results are saved')
    await type(field('Save results as'), 'pushed')
    expect(dialog().querySelector('[role="alert"]')).toBeNull()
  })

  it('clears stale local validation error when catalog load reconciles a seed type while preserving externalError', async () => {
    setCachedDslActionCatalog(null)
    let resolveCatalog!: (value: DslActionCatalog) => void
    const pending = new Promise<DslActionCatalog>(resolve => { resolveCatalog = resolve })
    vi.spyOn(apiClient, 'request').mockReturnValueOnce(pending)
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="kafka"
          seed={{ name: '', type: 'GET', target: '' }}
          phase="action"
          position="end"
          canInsertInside={false}
          onPlan={vi.fn()}
          onInsert={vi.fn()}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    await click('Insert action')
    expect(dialog().querySelector('[role="alert"]')?.textContent).toBe('Give the action a name.')

    await act(async () => {
      resolveCatalog(fullCatalog)
      await pending
    })
    expect(dialog().querySelector<HTMLSelectElement>('select[aria-label="Action type"]')!.value).toBe('kafka_produce')
    expect(dialog().querySelector('[role="alert"]')).toBeNull()

    // Now verify externalError survives catalog reconciliation.
    setCachedDslActionCatalog(null)
    let resolveCatalog2!: (value: DslActionCatalog) => void
    const pending2 = new Promise<DslActionCatalog>(resolve => { resolveCatalog2 = resolve })
    vi.spyOn(apiClient, 'request').mockReturnValueOnce(pending2)
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          key="with-external"
          protocol="kafka"
          seed={{ name: '', type: 'GET', target: '' }}
          phase="action"
          position="end"
          canInsertInside={false}
          onPlan={vi.fn()}
          onInsert={vi.fn()}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          externalError="Pending Source edits."
          library={null}
        />,
      )
    })
    await act(async () => {
      resolveCatalog2(fullCatalog)
      await pending2
    })
    expect(dialog().querySelector('[role="alert"]')?.textContent).toBe('Pending Source edits.')
  })

  it('calls onReconcilePlan without clearing externalError when stale placement reconciles to end', async () => {
    let rerenders = 0
    const onPlan = vi.fn(() => { /* real parent clears externalError in onPlan */ })
    const onReconcilePlan = vi.fn()
    const renderStale = async () => {
      rerenders += 1
      await act(async () => {
        root.render(
          <AuthorInsertDialog
            protocol="http"
            seed={{ name: 'Step', type: 'GET', target: '/ok' }}
            phase="action"
            position="inside"
            anchorLabel="Actions › Leaf"
            canInsertInside={false}
            insideSlots={[]}
            externalError="Pending Source edits."
            onPlan={onPlan}
            onReconcilePlan={onReconcilePlan}
            onInsert={vi.fn()}
            onInsertMany={vi.fn()}
            onClose={vi.fn()}
            library={null}
          />,
        )
      })
    }
    await renderStale()
    expect(rerenders).toBe(1)
    expect(onReconcilePlan).toHaveBeenCalledTimes(1)
    expect(onReconcilePlan).toHaveBeenCalledWith('action', 'end')
    expect(onPlan).not.toHaveBeenCalled()
    expect(dialog().querySelector('[role="alert"]')?.textContent).toBe('Pending Source edits.')
    // Rerendering with the same stale props must not fire onReconcilePlan again.
    await renderStale()
    expect(onReconcilePlan).toHaveBeenCalledTimes(1)
  })

  it('inserts paired Transaction (start + end) markers with validation and conflict checks', async () => {
    const onInsertMany = vi.fn()
    const transactionNameError = vi.fn((name: string) => name.toLowerCase() === 'outer' ? 'Already open around these steps.' : null)
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="http"
          seed={{ name: 'Action_1', type: 'GET', target: '' }}
          phase="action"
          position="end"
          canInsertInside={false}
          defaultTransactionName="Checkout"
          transactionNameError={transactionNameError}
          onPlan={vi.fn()}
          onInsert={vi.fn()}
          onInsertMany={onInsertMany}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    await select('workflow:transaction')
    expect(field('Transaction name').value).toBe('Checkout')
    expect(dialog().textContent).toContain('Inserts 2 steps: Start Checkout transaction, End Checkout transaction.')
    await type(field('Transaction name'), 'a||b')
    await click('Insert 2 steps')
    expect(dialog().querySelector('[role="alert"]')?.textContent).toContain('||')
    await type(field('Transaction name'), 'Outer')
    await click('Insert 2 steps')
    expect(dialog().querySelector('[role="alert"]')?.textContent).toBe('Already open around these steps.')
    await type(field('Transaction name'), 'Checkout')
    await click('Insert 2 steps')
    expect(onInsertMany).toHaveBeenCalledTimes(1)
    const [pair, label, spot] = onInsertMany.mock.lastCall!
    expect(pair).toHaveLength(2)
    expect(pair[0]).toMatchObject({ type: 'source_transaction', params: { function: 'lr_start_transaction', args: ['Checkout'] } })
    expect(pair[1]).toMatchObject({ type: 'source_transaction', params: { function: 'lr_end_transaction', args: ['Checkout', 'LR_AUTO'] } })
    expect(label).toBe('Transaction “Checkout”')
    expect(spot).toEqual({ name: 'End Checkout transaction', position: 'before' })
  })

  it('offers http_async_start named callback slots and rejects forbidden types', async () => {
    const onInsert = vi.fn()
    const slotActionError = vi.fn(() => 'Rendezvous is not permitted inside an async conversation callback.')
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="http"
          seed={{ name: 'Action_1', type: 'GET', target: '' }}
          phase="action"
          position="inside"
          anchorLabel="Actions › Poll"
          canInsertInside
          insideSlots={[
            { value: 'on_response', label: 'On response' },
            { value: 'on_request', label: 'Before request' },
            { value: 'on_body_chunk', label: 'On body chunk' },
          ]}
          insideSlot="on_response"
          slotActionError={slotActionError}
          onPlan={vi.fn()}
          onInsert={onInsert}
          onInsertMany={vi.fn()}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    const slotOptions = [...dialog().querySelectorAll('select[aria-label="Branch or slot"] option')].map(o => o.textContent)
    expect(slotOptions).toEqual(['On response', 'Before request', 'On body chunk'])
    await select('rendezvous')
    await type(field('Action name'), 'Barrier')
    await click('Insert action')
    expect(dialog().querySelector('[role="alert"]')?.textContent).toContain('not permitted inside an async conversation callback')
    expect(onInsert).not.toHaveBeenCalled()
  })

  it('validates multi-step transaction batches with slotBatchError before calling onInsertMany', async () => {
    const onInsertMany = vi.fn()
    const slotBatchError = vi.fn((actions: unknown[]) => actions.length > 1 ? 'An async conversation callback can hold at most 64 steps.' : null)
    await act(async () => {
      root.render(
        <AuthorInsertDialog
          protocol="http"
          seed={{ name: 'Action_1', type: 'GET', target: '' }}
          phase="action"
          position="inside"
          anchorLabel="Actions › Poll"
          canInsertInside
          insideSlots={[{ value: 'on_response', label: 'On response' }]}
          insideSlot="on_response"
          slotBatchError={slotBatchError}
          defaultTransactionName="PollTxn"
          onPlan={vi.fn()}
          onInsert={vi.fn()}
          onInsertMany={onInsertMany}
          onClose={vi.fn()}
          library={null}
        />,
      )
    })
    await select('workflow:transaction')
    await click('Insert 2 steps')
    expect(slotBatchError).toHaveBeenCalledTimes(1)
    expect(slotBatchError.mock.calls[0][0]).toHaveLength(2)
    expect(dialog().querySelector('[role="alert"]')?.textContent).toContain('at most 64 steps')
    expect(onInsertMany).not.toHaveBeenCalled()
  })
})

describe('AuthorInsertDialog action type templates', () => {
  it('starts an app launch step as a cold launch', async () => {
    setCachedDslActionCatalog({ protocols: ['appium'], common_fields: [], actions: [
      { type: 'appium_tap', protocols: ['appium'], summary: 'Taps', fields: [{ name: 'target', kind: 'string', required: true }] },
      { type: 'appium_launch_app', protocols: ['appium'], summary: 'Measures a launch', fields: [{ name: 'target', kind: 'string', required: true }, { name: 'params.mode', kind: 'enum', required: true, enum: ['cold', 'warm'] }] },
    ] })
    const onInsert = vi.fn()
    await act(async () => root.render(<AuthorInsertDialog protocol="appium" seed={{ name: 'Action_1', type: 'appium_tap', target: '', params: {} }} phase="action" position="end" canInsertInside={false}
      onPlan={() => undefined} onInsert={onInsert} onInsertMany={vi.fn()} onClose={() => undefined} library={null} />))
    await select('appium_launch_app')
    await type(field('Action name'), 'Cold start')
    await type(dialog().querySelector<HTMLInputElement>('[name="target"]')!, 'Contacts')
    await click('Insert action')
    expect(onInsert).toHaveBeenCalledWith(expect.objectContaining({ name: 'Cold start', type: 'appium_launch_app', target: 'Contacts', params: { mode: 'cold' } }))
  })
})
