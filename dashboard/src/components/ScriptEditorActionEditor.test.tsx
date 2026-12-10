// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useState, type ReactNode } from 'react'
import type { ScriptActionDefinition, ScriptAssertionDefinition } from '../types/scripts'
import { ForEachSourceContext } from './forEachSourceContext'
import { CatalogFieldDraftContext } from './catalogFieldDrafts'
import { ReferenceFieldContext } from './referenceFieldContext'
import { ActionEditor, ControlBranchEditor, ControlFlowFields } from './ScriptEditorActionEditor'
import { CODE_LINE_WRAP_STORAGE_KEY } from './codeLineWrapPreference'

vi.mock('./SourceCodeViewer', () => ({
  default: ({ ariaLabel, value }: { ariaLabel?: string; value: string }) => <pre aria-label={ariaLabel}>{value}</pre>,
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  window.localStorage.removeItem(CODE_LINE_WRAP_STORAGE_KEY)
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
  window.localStorage.removeItem(CODE_LINE_WRAP_STORAGE_KEY)
})

const steps = (): ScriptActionDefinition[] => ([
  { name: 'first', type: 'GET', target: '/a', params: { keep: 1 } },
  { name: 'second', type: 'POST', target: '/b' },
] as unknown as ScriptActionDefinition[])

const button = (text: string) =>
  [...container.querySelectorAll('button')].find(b => b.textContent === text) as HTMLButtonElement | undefined

const setInputValue = (input: HTMLInputElement, value: string) => {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!
  setter.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

const setSelectValue = (select: HTMLSelectElement, value: string) => {
  const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')!.set!
  setter.call(select, value)
  select.dispatchEvent(new Event('change', { bubbles: true }))
}

describe('ControlBranchEditor', () => {
  it('renders one structured row per step', () => {
    act(() => { root.render(<ControlBranchEditor label="Then steps" steps={steps()} onChange={() => {}} />) })
    expect(container.querySelectorAll('.control-step-row')).toHaveLength(2)
    expect(container.querySelector('.control-branch-header small')?.textContent).toBe('2 steps')
  })

  it('shows an empty hint and adds a default protocol-agnostic step', () => {
    let last: ScriptActionDefinition[] | null = null
    act(() => { root.render(<ControlBranchEditor label="Then steps" steps={[]} onChange={s => { last = s }} />) })
    expect(container.querySelector('.control-step-empty')).not.toBeNull()
    act(() => { button('+ Step')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(last).toHaveLength(1)
    // The default step seeds an empty type so the author picks one matching the protocol.
    expect(last![0].type).toBe('')
  })

  it('adds control_break / control_continue leaf steps', () => {
    let last: ScriptActionDefinition[] | null = null
    act(() => { root.render(<ControlBranchEditor label="Loop steps" steps={[]} onChange={s => { last = s }} />) })
    act(() => { button('+ Break')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(last![0].type).toBe('control_break')
    act(() => { root.render(<ControlBranchEditor label="Loop steps" steps={last!} onChange={s => { last = s }} />) })
    act(() => { button('+ Continue')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(last!.map(s => s.type)).toEqual(['control_break', 'control_continue'])
  })

  it('expands a nested control_loop step inline (recursive editor)', () => {
    const nested: ScriptActionDefinition[] = [
      { name: 'inner', type: 'control_loop', target: '', control: { count: 2, steps: [] } },
    ] as unknown as ScriptActionDefinition[]
    act(() => { root.render(<ControlBranchEditor label="Then steps" steps={nested} onChange={() => {}} />) })
    // The nested control step renders its own control-flow editor inline.
    expect(container.querySelector('.control-step-nested')).not.toBeNull()
    const headings = [...container.querySelectorAll('.control-flow-section h4')].map(h => h.textContent)
    expect(headings).toContain('Loop')
  })

  it('edits a step field while preserving its other (unknown) keys', () => {
    let last: ScriptActionDefinition[] | null = null
    act(() => { root.render(<ControlBranchEditor label="Then steps" steps={steps()} onChange={s => { last = s }} />) })
    const targetInput = container.querySelector('.control-step-row .control-step-target') as HTMLInputElement
    act(() => { setInputValue(targetInput, '/changed') })
    expect(last![0]).toEqual({ name: 'first', type: 'GET', target: '/changed', params: { keep: 1 } })
  })

  it('removes a step', () => {
    let last: ScriptActionDefinition[] | null = null
    act(() => { root.render(<ControlBranchEditor label="Then steps" steps={steps()} onChange={s => { last = s }} />) })
    const removeBtn = container.querySelector('.control-step-row .control-step-actions button.danger') as HTMLButtonElement
    act(() => { removeBtn.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(last!.map(s => s.name)).toEqual(['second'])
  })

  it('exposes a JSON escape hatch that swaps in a textarea', () => {
    act(() => { root.render(<ControlBranchEditor label="Then steps" steps={steps()} onChange={() => {}} />) })
    expect(container.querySelector('textarea')).toBeNull()
    act(() => { button('JSON')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const textarea = container.querySelector('textarea') as HTMLTextAreaElement
    expect(textarea).not.toBeNull()
    expect(JSON.parse(textarea.value)).toHaveLength(2)
  })

  it('windows structured steps beyond 100 and reveals remaining steps progressively', () => {
    const manySteps = Array.from({ length: 135 }, (_, idx) => ({
      name: `step_${idx + 1}`,
      type: 'GET',
      target: `/path/${idx + 1}`,
    })) as unknown as ScriptActionDefinition[]
    let latest = manySteps
    act(() => { root.render(<ControlBranchEditor label="Loop steps" steps={manySteps} onChange={s => { latest = s }} />) })
    expect(container.querySelectorAll('.control-step-row')).toHaveLength(100)
    const showNext = button('Show next 35 steps (100 of 135)')
    expect(showNext).toBeTruthy()
    act(() => { showNext?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(container.querySelectorAll('.control-step-row')).toHaveLength(135)
    expect(button('Show next 35 steps (100 of 135)')).toBeUndefined()

    act(() => { button('JSON')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    const textarea = container.querySelector('textarea') as HTMLTextAreaElement
    expect(JSON.parse(textarea.value)).toHaveLength(135)
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value')!.set!
      setter.call(textarea, JSON.stringify([{ name: 'replaced', type: 'POST', target: '/new' }]))
      textarea.dispatchEvent(new Event('input', { bubbles: true }))
    })
    act(() => {
      textarea.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    expect(latest.map(s => s.name)).toEqual(['replaced'])
  })
})

const labelInputIn = (root: HTMLElement, labelText: string) =>
  [...root.querySelectorAll('label')]
    .find(l => l.querySelector('span')?.textContent === labelText)
    ?.querySelector('input') as HTMLInputElement | undefined

const labelSelectIn = (root: HTMLElement, labelText: string) =>
  [...root.querySelectorAll('label')]
    .find(l => l.querySelector('span')?.textContent === labelText)
    ?.querySelector('select') as HTMLSelectElement | undefined

describe('ControlFlowFields', () => {
  function Controlled({ initial }: { initial: ScriptActionDefinition }) {
    const [action, setAction] = useState(initial)
    return <ControlFlowFields action={action} index={0} onUpdate={(_i, f, v) => setAction(a => ({ ...a, [f]: v }) as ScriptActionDefinition)} />
  }

  it('renders a condition editor for control_if (works in an HTTP script)', () => {
    act(() => { root.render(<Controlled initial={{ name: 'Branch', type: 'control_if', target: '', control: { condition: { op: 'eq' }, steps: [] } } as unknown as ScriptActionDefinition} />) })
    expect(labelInputIn(container, 'Condition Left')).toBeTruthy()
    expect(labelSelectIn(container, 'Operator')).toBeTruthy()
    // control_if has no loop-mode selector.
    expect(labelSelectIn(container, 'Loop Mode')).toBeFalsy()
  })

	it('edits named parallel branches and bounded concurrency', () => {
		act(() => { root.render(<Controlled initial={{
			name: 'Fan out', type: 'control_parallel', target: '',
			control: { concurrency: 4, branches: [{ name: 'one', steps: [] }, { name: 'two', steps: [] }] },
		} as unknown as ScriptActionDefinition} />) })
		expect(container.querySelector('.control-flow-section h4')?.textContent).toBe('Parallel branches')
		expect(container.querySelectorAll('.control-switch-case')).toHaveLength(2)
		const concurrency = labelInputIn(container, 'Concurrency')!
		act(() => { setInputValue(concurrency, '99') })
		expect(concurrency.value).toBe('16')
		act(() => { button('+ Branch')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
		expect(container.querySelectorAll('.control-switch-case')).toHaveLength(3)
	})

  it('offers Count / While / For-each loop modes and reveals foreach inputs', () => {
    act(() => { root.render(<Controlled initial={{ name: 'Loop', type: 'control_loop', target: '', control: { count: 3, steps: [] } } as unknown as ScriptActionDefinition} />) })
    const modeSelect = labelSelectIn(container, 'Loop Mode')!
    expect(modeSelect).toBeTruthy()
    expect([...modeSelect.options].map(o => o.value)).toEqual(['count', 'while', 'foreach'])
    expect(labelInputIn(container, 'Loop Count')).toBeTruthy()

    act(() => { setSelectValue(modeSelect, 'foreach') })
    expect(labelSelectIn(container, 'Data source')).toBeTruthy()
    expect(labelInputIn(container, 'Row variable')).toBeTruthy()
    expect(labelInputIn(container, 'Loop Count')).toBeFalsy()
  })

	it('authors ordered control_switch cases and a default branch', () => {
		act(() => {
			root.render(<Controlled initial={{
				name: 'Route', type: 'control_switch', target: '',
				control: {
					cases: [{ condition: { expr: 'var.kind == "a"' }, steps: [{ name: 'A', type: 'GET', target: '/a' }] }],
					default: [{ name: 'Fallback', type: 'GET', target: '/fallback' }],
				},
			} as unknown as ScriptActionDefinition} />)
		})
		expect(container.querySelector('.control-flow-section h4')?.textContent).toBe('Switch')
		expect(labelInputIn(container, 'CEL Expression (optional)')?.value).toBe('var.kind == "a"')
		expect(container.textContent).toContain('Case 1 steps')
		expect(container.textContent).toContain('Default steps')
		act(() => { button('+ Case')?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
		expect(container.querySelectorAll('.control-switch-case')).toHaveLength(2)
		act(() => { container.querySelector<HTMLButtonElement>('button[aria-label="Remove case 1"]')?.click() })
		expect(container.querySelectorAll('.control-switch-case')).toHaveLength(1)
	})
})

describe('ActionEditor transaction field', () => {
  const labelInput = (labelText: string) =>
    [...container.querySelectorAll('label')]
      .find(l => l.querySelector('span')?.textContent === labelText)
      ?.querySelector('input') as HTMLInputElement | undefined

  const renderEditor = (
    action: ScriptActionDefinition,
    options: { protocol?: string; isJmsScript?: boolean; inspector?: boolean; assertionUpdate?: (ai: number, ai2: number, field: keyof ScriptAssertionDefinition, value: unknown) => void; blockerRepair?: ReactNode } = {},
  ) => {
    const updates: Array<[number, string, unknown]> = []
    const noop = () => {}
    act(() => {
      root.render(
        <ActionEditor
          inspector={options.inspector}
          action={action}
          index={0}
          parameters={[]}
          onUpdate={(i, f, v) => updates.push([i, f as string, v])}
          onAddExtractor={noop}
          onUpdateExtractor={noop}
          onRemoveExtractor={noop}
          onAddAssertion={noop}
          onUpdateAssertion={options.assertionUpdate || noop}
          onRemoveAssertion={noop}
          onUpdateHeader={noop}
          onRemoveHeader={noop}
          onUpdateMetadata={noop}
          onRemoveMetadata={noop}
          onBeginParameterEdit={noop}
          methodColor={() => '#000'}
          protocol={options.protocol || 'http'}
          isBrowserScript={false}
          isJmsScript={options.isJmsScript || false}
          isSoapScript={false}
          issues={[]}
          blockerRepair={options.blockerRepair}
        />,
      )
    })
    return updates
  }

  it.each(['source_review', 'review_required'])('uses semantic theme colors for the %s badge', (type) => {
    renderEditor({ name: 'Review imported source', type } as ScriptActionDefinition)
    const badge = container.querySelector<HTMLElement>('.action-badge')!
    expect(badge.textContent).toBe(type)
    expect(badge.classList.contains('action-badge-review')).toBe(true)
    expect(badge.getAttribute('style')).toBeNull()
  })

  it('colours request badges with the method colour as text, never as a fill under white text', () => {
    renderEditor({ name: 'Login', type: 'POST', target: '/login' } as ScriptActionDefinition)
    const badge = container.querySelector<HTMLElement>('.action-badge')!
    expect(badge.classList.contains('action-badge-review')).toBe(false)
    expect(badge.style.color).toBe('rgb(0, 0, 0)')
    // A text token used as a fill failed contrast in the dark themes.
    expect(badge.style.background).toBe('')
  })

  it('shows the imported call for a transaction marker instead of request fields', () => {
    renderEditor({ name: 'Start 01_Login', type: 'source_transaction', params: { function: 'lr_start_transaction', args: ['"01_Login"'] } } as unknown as ScriptActionDefinition, { inspector: true })
    expect(labelInput('Transaction')).toBeUndefined()
    expect(labelInput('Target (path)')).toBeUndefined()
    expect(container.textContent).not.toContain('Headers')
    expect(container.querySelector('.form-hint code')?.textContent).toBe('lr_start_transaction("01_Login")')
    expect([...container.querySelectorAll('.inspector-section-tabs button')].map(button => button.textContent)[0]).toBe('Source call')
  })

  it('keeps the Transaction field on other imported calls such as rendezvous', () => {
    renderEditor({ name: 'Meet', type: 'rendezvous', params: { function: 'lr_rendezvous', key: 'checkout' } } as unknown as ScriptActionDefinition)
    expect(labelInput('Transaction')).toBeTruthy()
    expect(labelInput('Target (path)')).toBeUndefined()
    expect(container.querySelector('.form-hint')?.textContent).toContain('VUsers wait at rendezvous point checkout')
  })

  it('shows an empty Transaction field and tags the action on input', () => {
    const updates = renderEditor({ name: 'Login', type: 'POST', target: '/login' } as unknown as ScriptActionDefinition)
    const input = labelInput('Transaction')!
    expect(input).toBeTruthy()
    expect(input.value).toBe('')
    act(() => { setInputValue(input, 'Checkout') })
    expect(updates[updates.length - 1]).toEqual([0, 'metadata', { source_transaction: 'Checkout' }])
  })

  it('prefills the Transaction field from the existing tag', () => {
    renderEditor({ name: 'Login', type: 'POST', target: '/login', metadata: { source_transaction: 'Auth', keep: 1 } } as unknown as ScriptActionDefinition)
    expect(labelInput('Transaction')!.value).toBe('Auth')
  })

  it('shows imported Aura success checks without value fields and offers them only for HTTP', () => {
    const action: ScriptActionDefinition = { name: 'Aura batch', type: 'request', method: 'POST', target: '/aura', assertions: [{ type: 'aura_actions_success' }] }
    const addMenu = () => container.querySelector('.action-checks-add select') as HTMLSelectElement
    for (const protocol of ['http', 'http/1.1', 'http/2']) {
      renderEditor(action, { protocol, inspector: true })
      const row = container.querySelector('[aria-label="Check 1: Aura actions succeed"]')!
      expect(row.querySelectorAll('input, select')).toHaveLength(0)
      expect([...addMenu().options].map(option => option.value)).toContain('aura_actions_success')
    }
    for (const protocol of ['browser', 'grpc', 'soap', 'database', 'network', 'websocket', 'java_http', 'kafka']) {
      renderEditor({ ...action, assertions: [{ type: 'body_contains', value: 'ok' }] }, { protocol, inspector: true })
      expect([...addMenu().options].map(option => option.value)).not.toContain('aura_actions_success')
    }
  })

  it('adds an Aura success check with no other fields', () => {
    const added: unknown[] = []
    act(() => {
      root.render(<ActionEditor inspector action={{ name: 'Aura request', type: 'request', target: '/aura' }} index={0} parameters={[]} onUpdate={() => {}} onAddExtractor={() => {}} onUpdateExtractor={() => {}} onRemoveExtractor={() => {}}
        onAddAssertion={(_index, assertion) => added.push(assertion)} onUpdateAssertion={() => {}} onRemoveAssertion={() => {}} onUpdateHeader={() => {}} onRemoveHeader={() => {}} onUpdateMetadata={() => {}} onRemoveMetadata={() => {}}
        onBeginParameterEdit={() => {}} methodColor={() => '#000'} protocol="http" isBrowserScript={false} isJmsScript={false} isSoapScript={false} issues={[]} />)
    })
    act(() => { setSelectValue(container.querySelector('.action-checks-add select') as HTMLSelectElement, 'aura_actions_success') })
    expect(added).toEqual([{ type: 'aura_actions_success' }])
  })

  it('offers exact HTTP header and regex-capture checks with labelled fields', () => {
    renderEditor({
      name: 'Imported request',
      type: 'POST',
      target: '/service',
      assertions: [{ type: 'header_contains', value: 'Content-Type', expected: 'text/xml' }],
    } as unknown as ScriptActionDefinition, { inspector: true })

    const kinds = [...(container.querySelector('.action-checks-add select') as HTMLSelectElement).options].map(option => option.value)
    expect(kinds).toContain('header_contains')
    expect(kinds).toContain('body_regex_capture_equals')
    expect(container.querySelector<HTMLInputElement>('[aria-label="Check 1 header"]')?.value).toBe('Content-Type')
    expect(container.querySelector<HTMLInputElement>('[aria-label="Check 1 contains"]')?.value).toBe('text/xml')
  })

  it('preserves and edits authoritative ordered header occurrences', () => {
    const updates = renderEditor({
      name: 'Imported request',
      type: 'request',
      method: 'POST',
      target: '/service',
      headers: { 'x-trace': 'second', 'X-Map-Only': 'preserved' },
      header_list: [
        { name: 'X-Trace', value: 'first' },
        { name: 'x-trace', value: 'second' },
      ],
    } as unknown as ScriptActionDefinition)

    const names = [...container.querySelectorAll<HTMLInputElement>('.kv-key')].map(input => input.value)
    const values = [...container.querySelectorAll<HTMLInputElement>('.kv-val')].map(input => input.value)
    expect(names).toEqual(['X-Trace', 'x-trace', 'X-Map-Only'])
    expect(values).toEqual(['first', 'second', 'preserved'])

    act(() => { setInputValue(container.querySelectorAll<HTMLInputElement>('.kv-val')[1], 'updated') })
    expect(updates.slice(-2)).toEqual([
      [0, 'header_list', [
        { name: 'X-Trace', value: 'first' },
        { name: 'x-trace', value: 'updated' },
      ]],
      [0, 'headers', { 'X-Map-Only': 'preserved', 'x-trace': 'updated' }],
    ])
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Remove header 1"]')).toBeTruthy()
  })

  it('promotes a compatibility-only header renamed to an ordered name instead of hiding it', () => {
    const updates = renderEditor({
      name: 'Imported request',
      type: 'request',
      method: 'GET',
      target: '/service',
      headers: { 'X-Trace': 'first', 'X-Map-Only': 'extra' },
      header_list: [{ name: 'X-Trace', value: 'first' }],
    } as unknown as ScriptActionDefinition)

    const compatibilityName = container.querySelector<HTMLInputElement>('input[aria-label="Header X-Map-Only name"]')!
    act(() => { setInputValue(compatibilityName, 'x-trace') })
    expect(updates.slice(-2)).toEqual([
      [0, 'header_list', [
        { name: 'X-Trace', value: 'first' },
        { name: 'x-trace', value: 'extra' },
      ]],
      [0, 'headers', { 'x-trace': 'extra' }],
    ])
  })

  it('surfaces base64 request-body semantics and allows an explicit switch to plain text', () => {
    const updates = renderEditor({
      name: 'Binary request',
      type: 'request',
      method: 'POST',
      target: '/upload',
      body: 'SGVsbG8=',
      body_encoding: ' Base64 ',
    } as unknown as ScriptActionDefinition)

    const representation = labelSelectIn(container, 'Body representation')!
    expect(representation.value).toBe('base64')
    expect(container.querySelector<HTMLTextAreaElement>('.body-textarea')?.value).toBe('SGVsbG8=')
    expect(container.textContent).toContain('runtime decodes it before sending')

    act(() => { setSelectValue(representation, '') })
    expect(updates[updates.length - 1]).toEqual([0, 'body_encoding', undefined])
  })

  it('allows HTTP request bodies to disable word wrapping and persists the source-view preference', () => {
    renderEditor({
      name: 'Long request',
      type: 'request',
      method: 'POST',
      target: '/policy',
      body: '{"policy":"a very long value"}',
    } as unknown as ScriptActionDefinition)

    const textarea = container.querySelector<HTMLTextAreaElement>('.body-textarea')!
    expect(textarea.wrap).toBe('soft')

    act(() => {
      button('Word Wrap: On')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(textarea.wrap).toBe('off')
    expect(textarea.dataset.wordWrap).toBe('false')
    expect(window.localStorage.getItem(CODE_LINE_WRAP_STORAGE_KEY)).toBe('off')
  })

  it.each([
    ['WebSocket', { name: 'Send', type: 'ws_send', target: '/events', body: '{"event":"ping"}' }, { protocol: 'websocket' }],
    ['gRPC stream', { name: 'Stream', type: 'grpc_bidi_stream', target: 'Events/Stream', params: { messages: ['{"id":1}', '{"id":2}'] } }, { protocol: 'grpc' }],
    ['database', { name: 'Query', type: 'db_query', target: 'select * from events', params: { binds: ['{{param.id}}'] } }, { protocol: 'database' }],
    ['network', { name: 'TCP', type: 'tcp_request', target: 'localhost:9000', body: 'ping' }, { protocol: 'network' }],
    ['JMS', { name: 'Publish', type: 'jms_publish', target: 'events', body: '{"event":"ping"}' }, { protocol: 'jms', isJmsScript: true }],
  ])('exposes and applies word wrapping for %s code fields', (_label, action, options) => {
    renderEditor(action as unknown as ScriptActionDefinition, options)

    const textareas = Array.from(container.querySelectorAll<HTMLTextAreaElement>('.body-textarea'))
    expect(textareas.length).toBeGreaterThan(0)
    expect(textareas.every(textarea => textarea.wrap === 'soft')).toBe(true)
    expect(button('Word Wrap: On')).toBeDefined()

    act(() => {
      button('Word Wrap: On')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(textareas.every(textarea => textarea.wrap === 'off')).toBe(true)
    expect(button('Word Wrap: Off')).toBeDefined()
  })

  it('shows a formatted XML projection without changing the executable body', () => {
    const body = '<env:Envelope xmlns:env="urn:soap"><env:Body><Check><Username>{{secret.USERNAME}}</Username></Check></env:Body></env:Envelope>'
    const updates = renderEditor({
      name: 'SOAP request',
      type: 'request',
      method: 'POST',
      target: '/policy',
      headers: { 'Content-Type': 'application/xml' },
      body,
    } as unknown as ScriptActionDefinition)

    act(() => {
      button('Word Wrap: On')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const preview = container.querySelector<HTMLElement>('[aria-label="Formatted XML body preview"]')
    expect(preview?.textContent).toContain('\n  <env:Body>')
    expect(preview?.textContent).toContain('\n      <Username>{{secret.USERNAME}}</Username>')
    expect(container.textContent).toContain('stored request body and executable DSL payload are unchanged')
    expect(updates).toEqual([])

    const rawEditor = container.querySelector<HTMLDetailsElement>('.body-xml-raw-editor')
    expect(rawEditor?.open).toBe(false)
    expect(rawEditor?.querySelector<HTMLTextAreaElement>('textarea')?.value).toBe(body)
  })

  it('keeps mixed-content XML in the exact raw editor when wrapping is disabled', () => {
    const body = '<p>Hello <b>world</b> again</p>'
    const updates = renderEditor({
      name: 'Mixed XML request',
      type: 'request',
      method: 'POST',
      target: '/message',
      body,
    } as unknown as ScriptActionDefinition)

    act(() => {
      button('Word Wrap: On')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[aria-label="Formatted XML body preview"]')).toBeNull()
    expect(container.querySelector<HTMLTextAreaElement>('.body-textarea')?.value).toBe(body)
    expect(container.querySelector<HTMLTextAreaElement>('.body-textarea')?.wrap).toBe('off')
    expect(updates).toEqual([])
  })

  it('does not hide an imported body on a method that normally has no body editor', () => {
    renderEditor({
      name: 'GET with authored body',
      type: 'request',
      method: 'GET',
      target: '/search',
      body: 'preserve-me',
    } as unknown as ScriptActionDefinition)

    expect(container.querySelector<HTMLTextAreaElement>('.body-textarea')?.value).toBe('preserve-me')
  })

  it('shows durable execution blockers independently of legacy review metadata', () => {
    renderEditor({
      name: 'Missing input',
      type: 'request',
      method: 'GET',
      target: '/orders/{{var.order_id}}',
      metadata: { execution_blocker: 'import_missing_variables' },
    } as unknown as ScriptActionDefinition)

    const pill = [...container.querySelectorAll<HTMLElement>('.action-signal-pill')]
      .find(element => element.textContent === 'blocked')
    // The pill says what blocks replay in words, not as a raw code.
    expect(pill?.getAttribute('title')).toBe('Blocks replay: Import missing variables')
  })

  it('titles a blocked pill on a step awaiting runtime support as not clearable yet', () => {
    renderEditor({ name: 'Produce', type: 'kafka_produce', target: 'orders', metadata: { execution_blocker: 'import_review_required', import_review: { reason_codes: ['jmeter_messaging_compatibility_unverified'], resolution: 'awaiting_runtime_support' } } } as unknown as ScriptActionDefinition)
    const pill = [...container.querySelectorAll<HTMLElement>('.action-signal-pill')].find(element => element.textContent === 'blocked')
    expect(pill?.getAttribute('title')).toBe('Blocks replay: Review imported behavior. Cannot be cleared yet: APEX cannot yet run this step as the source does, so it stays blocked after any repair. No edit or review mark makes it runnable in this release.')
  })

  it('titles a blocked pill by what each blocker asks for', () => {
    renderEditor({ name: 'web_set_sockets_option_15', type: 'source_review', target: 'web_set_sockets_option', metadata: { execution_blockers: ['restored_body_required', 'legacy_tls_replacement'] } } as unknown as ScriptActionDefinition)
    const pill = [...container.querySelectorAll<HTMLElement>('.action-signal-pill')].find(element => element.textContent === 'blocked')
    expect(pill?.getAttribute('title')).toBe('Blocks replay: Choose supported TLS settings, Restore protected request body')
  })

  it('never titles a step blocked for an encrypted proxy password an older import stamped', () => {
    // Only an unbound secret on a Custom proxy blocks; the stamped code is a call-out.
    renderEditor({ name: 'Proxy settings', type: 'source_review', target: '', metadata: { execution_blockers: ['legacy_tls_replacement', 'encrypted_proxy_password'] } } as unknown as ScriptActionDefinition)
    const pill = [...container.querySelectorAll<HTMLElement>('.action-signal-pill')].find(element => element.textContent === 'blocked')
    expect(pill?.getAttribute('title')).toBe('Blocks replay: Choose supported TLS settings')
    renderEditor({ name: 'Proxy settings', type: 'source_review', target: '', metadata: { execution_blocker: 'encrypted_proxy_password' } } as unknown as ScriptActionDefinition)
    expect([...container.querySelectorAll<HTMLElement>('.action-signal-pill')].some(element => element.textContent === 'blocked')).toBe(false)
  })

  it('shows the blocker repair slot under the header only while the step blocks replay', () => {
    const blocked = { name: 'web_set_sockets_option_15', type: 'source_review', target: 'web_set_sockets_option', metadata: { execution_blocker: 'legacy_tls_replacement' } } as unknown as ScriptActionDefinition
    renderEditor(blocked, { inspector: true, blockerRepair: <section data-testid="blocker-repair" /> })
    const slot = container.querySelector('[data-testid="blocker-repair"]')
    expect(slot).not.toBeNull()
    expect(slot?.previousElementSibling?.classList.contains('action-editor-top')).toBe(true)
    renderEditor({ ...blocked, metadata: { migration_change: 'legacy TLS replaced' } } as unknown as ScriptActionDefinition, { inspector: true, blockerRepair: <section data-testid="blocker-repair" /> })
    expect(container.querySelector('[data-testid="blocker-repair"]')).toBeNull()
  })

  it('describes a review marker as sending nothing, not as a replayed source call', () => {
    renderEditor({
      name: 'web_set_sockets_option_15', type: 'source_review', target: 'web_set_sockets_option',
      metadata: { execution_blocker: 'legacy_tls_replacement', source_function: 'web_set_sockets_option', source_file: 'vuser_init.c', source_line: 15 },
    } as unknown as ScriptActionDefinition, { inspector: true })
    const hint = container.querySelector('.form-hint')
    expect(hint?.textContent).toBe('Review marker for web_set_sockets_option at vuser_init.c:15. It sends nothing; replay refuses to run while it carries a blocker.')
    expect(container.textContent).not.toContain('Replays the source call')
    // Without a blocker or a recorded location it still sends nothing.
    renderEditor({ name: 'Unconverted call', type: 'source_review', params: { function: 'lr_custom_call' } } as unknown as ScriptActionDefinition, { inspector: true })
    expect(container.querySelector('.form-hint')?.textContent).toBe('Review marker for lr_custom_call. It sends nothing.')
  })

  it('renders separate RE2 pattern and expected-value fields', () => {
    renderEditor({
      name: 'Imported request',
      type: 'POST',
      target: '/service',
      assertions: [{ type: 'body_regex_capture_equals', value: '<code>([^<]+)</code>', expected: '500' }],
    } as unknown as ScriptActionDefinition, { inspector: true })

    const pattern = container.querySelector<HTMLInputElement>('[aria-label="Check 1 pattern"]')!
    expect(pattern.value).toBe('<code>([^<]+)</code>')
    expect(pattern.placeholder).toBe('RE2 pattern')
    expect(container.querySelector<HTMLInputElement>('[aria-label="Check 1 equals"]')?.value).toBe('500')
  })

  it.each([
    ['cookie_clear', 'has no response to extract or check'],
    ['http_sequence', 'Select an individual request'],
  ])('explains unavailable response checks for %s in the inspector', (type, explanation) => {
    renderEditor({ name: 'Control', type } as ScriptActionDefinition, { inspector: true })
    act(() => button('Correlation & checks (0)')!.click())
    const note = [...container.querySelectorAll('.sub-section')].find(element => element.textContent?.includes(explanation))
    expect(note).toBeTruthy()
    expect(note?.closest('[hidden]')).toBeNull()
  })

  it('summarizes an http_sequence action without listing grouped child requests', () => {
    renderEditor({
      name: 'Login Flow',
      type: 'http_sequence',
      params: {
        requests: [
          { name: 'Login', method: 'POST', target: '/login', extractors: [{ name: 'session_id', source: 'body', type: 'json', expression: '$.token' }] },
          {
            name: 'Profile',
            method: 'GET',
            target: '/me',
            headers: { 'x-trace': 'second' },
            header_list: [
              { name: 'X-Trace', value: 'first' },
              { name: 'x-trace', value: 'second' },
            ],
          },
        ],
      },
    } as unknown as ScriptActionDefinition)
    const headings = [...container.querySelectorAll('.http-sequence-section h4')].map(h => h.textContent)
    expect(headings).toEqual(['Sequence Summary'])
    const text = container.textContent || ''
    expect(text).toContain('2 req')
    expect(text).toContain('2 hdr')
    expect(text).toContain('1 ext')
    expect(text).not.toContain('Profile')
    expect(text).not.toContain('/login')
    expect(text).not.toContain('session_id')
  })

  it('associates the Transaction input with an accessible SLA hint via aria-describedby', () => {
    renderEditor({
      name: 'Checkout step',
      type: 'GET',
      target: '/checkout',
      metadata: { source_transaction: 'Checkout' },
    } as unknown as ScriptActionDefinition)

    const txInput = container.querySelector<HTMLInputElement>('input[placeholder="(none)"]')
    expect(txInput).not.toBeNull()
    expect(txInput?.value).toBe('Checkout')

    const describedById = txInput?.getAttribute('aria-describedby')
    expect(describedById).toBeTruthy()
    const hint = describedById ? document.getElementById(describedById) : null
    expect(hint?.tagName).toBe('SMALL')
    expect(hint?.classList.contains('field-hint')).toBe(true)
    expect(hint?.textContent).toBe('Timed and aggregated (TPS, percentiles, pass/fail); transaction and phase SLAs attach to this name.')

    const labelledById = txInput?.getAttribute('aria-labelledby')
    expect(labelledById ? document.getElementById(labelledById)?.textContent : null).toBe('Transaction')
  })
})

describe('ControlFlowFields for_each data source picker', () => {
  const foreachAction = (source = ''): ScriptActionDefinition => ({
    name: 'Iterate rows',
    type: 'control_loop',
    target: '',
    control: {
      for_each: { source, var: 'row' },
      steps: [],
    },
  })

  function setForEachSelect(select: HTMLSelectElement, value: string) {
    select.value = value
    select.dispatchEvent(new Event('change', { bubbles: true }))
  }

  function setForEachInput(input: HTMLInputElement, value: string) {
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set
    setter?.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
    input.dispatchEvent(new Event('change', { bubbles: true }))
  }

  it('lists script datasets and shared data grouped in a select, shows column bindings, and supports selecting an option', async () => {
    const onUpdate = vi.fn()
    await act(async () => root.render(
      <ForEachSourceContext.Provider value={[
        { name: 'users', group: 'dataset', label: 'users', columns: ['email', 'role'] },
        { name: 'orders', group: 'shared', label: 'orders', columns: ['order_id'] },
      ]}>
        <ControlFlowFields action={foreachAction('users')} index={0} onUpdate={onUpdate} />
      </ForEachSourceContext.Provider>,
    ))

    const select = container.querySelector('select[aria-label="Data source"]') as HTMLSelectElement
    expect(select).not.toBeNull()
    expect(select.value).toBe('users')
    expect(Array.from(select.querySelectorAll('optgroup')).map(g => g.label)).toEqual([
      'Datasets in this script',
      'Shared data',
    ])
    expect(container.querySelector('input[aria-label="Data source name"]')).toBeNull()
    expect(container.textContent).toContain('Row variable')
    expect(container.textContent).toContain('{{var.row.email}}, {{var.row.role}}')

    await act(async () => setForEachSelect(select, 'orders'))
    expect(onUpdate).toHaveBeenCalledWith(
      0,
      'control',
      expect.objectContaining({
        for_each: { source: 'orders', var: 'row' },
      }),
    )
  })

  it('keeps custom mode sticky across matching prefixes without erasing the current source and warns when unmatched', async () => {
    const onUpdate = vi.fn()
    let current = foreachAction('users')
    const rerenderWith = async (source: string) => {
      current = foreachAction(source)
      await act(async () => root.render(
        <ForEachSourceContext.Provider value={[{ name: 'users', group: 'dataset', label: 'users', columns: ['email'] }]}>
          <ControlFlowFields action={current} index={0} onUpdate={(idx, field, val) => {
            onUpdate(idx, field, val)
            if (field === 'control') current = { ...current, control: val as Record<string, any> }
          }} />
        </ForEachSourceContext.Provider>,
      ))
    }
    await rerenderWith('users')

    const select = container.querySelector('select[aria-label="Data source"]') as HTMLSelectElement
    await act(async () => setForEachSelect(select, '__custom__'))
    expect(onUpdate).not.toHaveBeenCalled()
    const nameInput = container.querySelector('input[aria-label="Data source name"]') as HTMLInputElement
    expect(nameInput).not.toBeNull()
    expect(nameInput.value).toBe('users')

    // Re-rendering while typing a matching prefix must keep the custom input open.
    await rerenderWith('users')
    expect(container.querySelector('input[aria-label="Data source name"]')).not.toBeNull()

    await act(async () => setForEachInput(nameInput, 'users_eu'))
    await rerenderWith('users_eu')
    expect(onUpdate).toHaveBeenLastCalledWith(
      0,
      'control',
      expect.objectContaining({
        for_each: { source: 'users_eu', var: 'row' },
      }),
    )
    expect(container.textContent).toContain('No dataset or shared alias has this name yet. Until one is added or bound, the loop runs no rows.')

    await act(async () => setForEachSelect(select, 'users'))
    await rerenderWith('users')
    expect(container.querySelector('input[aria-label="Data source name"]')).toBeNull()
  })

  it('keeps the select with Other name when no known sources exist and shows custom input for undeclared names', async () => {
    const onUpdate = vi.fn()
    await act(async () => root.render(
      <ForEachSourceContext.Provider value={[]}>
        <ControlFlowFields action={foreachAction('custom_rows')} index={0} onUpdate={onUpdate} />
      </ForEachSourceContext.Provider>,
    ))

    const select = container.querySelector('select[aria-label="Data source"]') as HTMLSelectElement
    expect(select).not.toBeNull()
    expect(select.value).toBe('__custom__')
    expect(Array.from(select.options).map(o => o.value)).toEqual(['', '__custom__'])
    const input = container.querySelector('input[aria-label="Data source name"]') as HTMLInputElement
    expect(input.value).toBe('custom_rows')
    expect(container.textContent).toContain('No dataset or shared alias has this name yet. Until one is added or bound, the loop runs no rows.')
  })

  it('adds HTTP compatibility headers and JMS headers/properties via inline draft rows without window.prompt and resets draft rows on index change', () => {
    const promptSpy = vi.spyOn(window, 'prompt').mockImplementation(() => {
      throw new Error('window.prompt should never be called')
    })
    const onUpdateHeader = vi.fn()
    const onUpdateMetadata = vi.fn()
    const noop = () => {}

    const renderHttpWithCompatHeaders = (idx = 0) => {
      act(() => {
        root.render(
          <ActionEditor
            action={{
              name: 'Compat Call',
              type: 'request',
              method: 'GET',
              target: '/items',
              headers: { 'X-Existing': '1' },
            } as unknown as ScriptActionDefinition}
            index={idx}
            parameters={[]}
            onUpdate={noop}
            onAddExtractor={noop}
            onUpdateExtractor={noop}
            onRemoveExtractor={noop}
            onAddAssertion={noop}
            onUpdateAssertion={noop}
            onRemoveAssertion={noop}
            onUpdateHeader={onUpdateHeader}
            onRemoveHeader={noop}
            onUpdateMetadata={onUpdateMetadata}
            onRemoveMetadata={noop}
            onBeginParameterEdit={noop}
            methodColor={() => '#000'}
            protocol="http"
            isBrowserScript={false}
            isJmsScript={false}
            isSoapScript={false}
            issues={[]}
          />,
        )
      })
    }

    try {
      renderHttpWithCompatHeaders(0)
      const addBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Add header"]')!
      expect(addBtn).toBeTruthy()
      act(() => { addBtn.click() })
      const keyInput = container.querySelector<HTMLInputElement>('input[aria-label="New header name"]')!
      const valInput = container.querySelector<HTMLInputElement>('input[aria-label="New header value"]')!
      expect(keyInput).toBeTruthy()

      // Reject forbidden prototype keys and duplicate existing keys with inline alert feedback.
      act(() => { setForEachInput(keyInput, '__proto__') })
      act(() => { keyInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })) })
      expect(keyInput.getAttribute('aria-invalid')).toBe('true')
      expect(container.querySelector('[role="alert"]')?.textContent).toContain('not allowed')
      expect(onUpdateHeader).not.toHaveBeenCalled()

      act(() => { setForEachInput(keyInput, 'X-Existing') })
      act(() => { keyInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })) })
      expect(keyInput.getAttribute('aria-invalid')).toBe('true')
      expect(container.querySelector('[role="alert"]')?.textContent).toContain('already exists')
      expect(onUpdateHeader).not.toHaveBeenCalled()

      act(() => {
        setForEachInput(keyInput, 'X-Correlation')
        setForEachInput(valInput, 'abc-123')
      })
      act(() => {
        valInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
      })
      expect(onUpdateHeader).toHaveBeenCalledWith(0, 'X-Correlation', 'X-Correlation', 'abc-123')
      expect(container.querySelector('input[aria-label="New header name"]')).toBeNull()
      expect(document.activeElement).toBe(container.querySelector('button[aria-label="Add header"]'))

      // Escape cancels (restoring focus to + Add) and index change resets open draft rows.
      const addBtnAfterCommit = container.querySelector<HTMLButtonElement>('button[aria-label="Add header"]')!
      act(() => { addBtnAfterCommit.click() })
      const reopenInput = container.querySelector<HTMLInputElement>('input[aria-label="New header name"]')!
      act(() => {
        reopenInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      })
      expect(container.querySelector('input[aria-label="New header name"]')).toBeNull()
      expect(document.activeElement).toBe(container.querySelector('button[aria-label="Add header"]'))

      act(() => { container.querySelector<HTMLButtonElement>('button[aria-label="Add header"]')!.click() })
      expect(container.querySelector('input[aria-label="New header name"]')).toBeTruthy()
      renderHttpWithCompatHeaders(1)
      expect(container.querySelector('input[aria-label="New header name"]')).toBeNull()

      // JMS inline header & metadata draft rows + accessible Add/Remove buttons.
      act(() => {
        root.render(
          <ActionEditor
            action={{
              name: 'Publish order',
              type: 'jms_publish',
              target: 'orders.queue',
              headers: { JMSCorrelationID: 'corr-1' },
              metadata: { priority: '4' },
            } as unknown as ScriptActionDefinition}
            index={0}
            parameters={[]}
            onUpdate={noop}
            onAddExtractor={noop}
            onUpdateExtractor={noop}
            onRemoveExtractor={noop}
            onAddAssertion={noop}
            onUpdateAssertion={noop}
            onRemoveAssertion={noop}
            onUpdateHeader={onUpdateHeader}
            onRemoveHeader={noop}
            onUpdateMetadata={onUpdateMetadata}
            onRemoveMetadata={noop}
            onBeginParameterEdit={noop}
            methodColor={() => '#000'}
            protocol="jms"
            isBrowserScript={false}
            isJmsScript
            isSoapScript={false}
            issues={[]}
          />,
        )
      })
      expect(container.querySelector('button[aria-label="Remove header JMSCorrelationID"]')).toBeTruthy()
      expect(container.querySelector('button[aria-label="Remove property priority"]')).toBeTruthy()
      const addJmsHeaderBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Add message header"]')!
      const addJmsPropBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Add message property"]')!
      expect(addJmsHeaderBtn).toBeTruthy()
      expect(addJmsPropBtn).toBeTruthy()
      act(() => { addJmsHeaderBtn.click(); addJmsPropBtn.click() })
      const newJmsHeader = container.querySelector<HTMLInputElement>('input[aria-label="New message header name"]')!
      const newJmsHeaderVal = container.querySelector<HTMLInputElement>('input[aria-label="New message header value"]')!
      const newJmsProp = container.querySelector<HTMLInputElement>('input[aria-label="New message property name"]')!
      const newJmsPropVal = container.querySelector<HTMLInputElement>('input[aria-label="New message property value"]')!
      act(() => {
        setForEachInput(newJmsHeader, 'JMSType')
        setForEachInput(newJmsHeaderVal, 'OrderCreated')
        setForEachInput(newJmsProp, 'env')
        setForEachInput(newJmsPropVal, 'staging')
      })
      act(() => {
        newJmsHeaderVal.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
        newJmsPropVal.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
      })
      expect(onUpdateHeader).toHaveBeenCalledWith(0, 'JMSType', 'JMSType', 'OrderCreated')
      expect(onUpdateMetadata).toHaveBeenCalledWith(0, 'env', 'env', 'staging')
      expect(promptSpy).not.toHaveBeenCalled()
    } finally {
      promptSpy.mockRestore()
    }
  })

  it('renders inline bodyEditor slot on POST, + Add body bar on GET, collapsible Headers preview, and two-way Query params with {{...}} templates', () => {
    const noop = () => {}
    const onUpdate = vi.fn()
    let currentAction: ScriptActionDefinition = {
      name: 'Search Orders',
      type: 'GET',
      target: '/orders?customer={{param.customer}}&page=1',
      header_list: [
        { name: 'Authorization', value: 'Bearer {{var.token}}' },
        { name: 'Content-Type', value: 'application/json; charset=utf-8' },
        { name: 'X-Trace', value: 'abc' },
      ],
    }

    const renderAction = () => {
      root.render(
        <ActionEditor
          inspector
          action={currentAction}
          index={0}
          parameters={[]}
          onUpdate={(idx, field, val) => {
            onUpdate(idx, field, val)
            currentAction = { ...currentAction, [field]: val }
            renderAction()
          }}
          onAddExtractor={noop}
          onUpdateExtractor={noop}
          onRemoveExtractor={noop}
          onAddAssertion={noop}
          onUpdateAssertion={noop}
          onRemoveAssertion={noop}
          onUpdateHeader={noop}
          onRemoveHeader={noop}
          onUpdateMetadata={noop}
          onRemoveMetadata={noop}
          onBeginParameterEdit={noop}
          methodColor={() => '#000'}
          protocol="http"
          isBrowserScript={false}
          isJmsScript={false}
          isSoapScript={false}
          issues={[]}
          bodyEditor={<div data-testid="inline-body-slot">Inline body workspace</div>}
        />,
      )
    }
    const rerender = () => {
      act(() => renderAction())
    }

    rerender()

    // No legacy 'Edit request body in center' stub; GET without body shows compact + Add body bar.
    expect(Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Edit request body in center')).toBeUndefined()
    expect(container.querySelector('[data-testid="inline-body-slot"]')).toBeNull()
    expect(container.querySelector('.body-empty-bar')?.textContent).toContain('Request body · None')

    // Two-way Query params (2) disclosure preserves {{param.customer}} verbatim when editing sibling param.
    const queryToggle = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.includes('Query params'))!
    expect(queryToggle.textContent).toContain('2')
    act(() => queryToggle.click())
    const param1Val = container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 1 value"]')!
    const param2Val = container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 2 value"]')!
    expect(param1Val.value).toBe('{{param.customer}}')
    expect(param2Val.value).toBe('1')
    act(() => setForEachInput(param2Val, '2'))
    expect(onUpdate).toHaveBeenLastCalledWith(0, 'target', '/orders?customer={{param.customer}}&page=2')
    rerender()

    // Collapsible Headers (3) shows prioritized collapsed summary and re-expands on + Add.
    const headersToggle = Array.from(container.querySelectorAll<HTMLButtonElement>('.sub-header-toggle')).find(b => b.textContent?.includes('Headers'))!
    expect(headersToggle.getAttribute('aria-expanded')).toBe('true')
    act(() => headersToggle.click())
    expect(headersToggle.getAttribute('aria-expanded')).toBe('false')
    expect(container.querySelector('.sub-header-preview')?.textContent).toBe('Content-Type: application/json · Authorization · +1 more')
    act(() => container.querySelector<HTMLButtonElement>('button[aria-label="Add header"]')!.click())
    expect(headersToggle.getAttribute('aria-expanded')).toBe('true')

    // Clicking + Add body seeds body: '' and reveals the inline bodyEditor slot directly in Request.
    const addBodyBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.body-empty-bar button')).find(b => b.textContent === '+ Add body')!
    act(() => addBodyBtn.click())
    expect(onUpdate).toHaveBeenCalledWith(0, 'body', '')
    rerender()
    expect(container.querySelector('[data-testid="inline-body-slot"]')?.textContent).toBe('Inline body workspace')
  })

  it('keeps stable Query params row identity across multi-row + Add, clearing committed rows, and external target swaps', () => {
    const noop = () => {}
    const onUpdate = vi.fn()
    let currentAction: ScriptActionDefinition = {
      name: 'MultiParam',
      type: 'GET',
      target: '/search',
    }
    let rejectUpdates = false
    const renderAction = () => {
      root.render(
        <ActionEditor
          inspector
          action={currentAction}
          index={0}
          parameters={[]}
          onUpdate={(idx, field, val) => {
            onUpdate(idx, field, val)
            if (rejectUpdates) return
            currentAction = { ...currentAction, [field]: val }
            renderAction()
          }}
          onAddExtractor={noop}
          onUpdateExtractor={noop}
          onRemoveExtractor={noop}
          onAddAssertion={noop}
          onUpdateAssertion={noop}
          onRemoveAssertion={noop}
          onUpdateHeader={noop}
          onRemoveHeader={noop}
          onUpdateMetadata={noop}
          onRemoveMetadata={noop}
          onBeginParameterEdit={noop}
          methodColor={() => '#000'}
          protocol="http"
          isBrowserScript={false}
          isJmsScript={false}
          isSoapScript={false}
          issues={[]}
        />,
      )
    }
    const rerender = () => {
      act(() => renderAction())
    }
    rerender()

    const queryToggle = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.includes('Query params'))!
    act(() => queryToggle.click())
    const addQueryBtn = () => container.querySelector<HTMLButtonElement>('button[aria-label="Add query parameter"]')!

    // Click + Add twice, type 'a' then 'b' into row 2: focus must remain on row 2 producing key 'ab' (not teleport to row 1).
    act(() => { addQueryBtn().click() })
    act(() => { addQueryBtn().click() })
    const row2Key = container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 2 name"]')!
    row2Key.focus()
    act(() => { setForEachInput(row2Key, 'a') })
    rerender()
    expect(document.activeElement).toBe(row2Key)
    act(() => { setForEachInput(row2Key, 'ab') })
    rerender()
    expect(document.activeElement).toBe(row2Key)
    expect(currentAction.target).toBe('/search?ab=')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 1 name"]')?.value).toBe('')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 2 name"]')?.value).toBe('ab')

    // Clearing committed row 1 keeps focus on row 1 in place while stripping it from serialized target.
    currentAction = { name: 'TwoParams', type: 'GET', target: '/search?a=1&b=2' }
    rerender()
    const key1 = container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 1 name"]')!
    const val1 = container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 1 value"]')!
    key1.focus()
    act(() => {
      setForEachInput(key1, '')
      setForEachInput(val1, '')
    })
    rerender()
    expect(document.activeElement).toBe(key1)
    expect(currentAction.target).toBe('/search?b=2')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 2 name"]')?.value).toBe('b')

    // External target replacement clears stale uncommitted blank rows.
    currentAction = { name: 'UndoAction', type: 'GET', target: '/other?x=9' }
    rerender()
    expect(container.querySelectorAll('input[aria-label$="name"]')).toHaveLength(1)
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 1 name"]')?.value).toBe('x')

    // Removing an uncommitted blank row added via + Add does not emit a redundant onUpdate.
    const callsBeforeBlankRemove = onUpdate.mock.calls.length
    act(() => { addQueryBtn().click() })
    expect(container.querySelectorAll('input[aria-label$="name"]')).toHaveLength(2)
    const removeButtons = container.querySelectorAll<HTMLButtonElement>('button[aria-label^="Remove query parameter"]')
    act(() => { removeButtons[1].click() })
    expect(container.querySelectorAll('input[aria-label$="name"]')).toHaveLength(1)
    expect(onUpdate.mock.calls.length).toBe(callsBeforeBlankRemove)

    // Collapsible Headers wraps button inside <h4> (never <h4> inside <button>) and preserves bare flags in Query params.
    expect(container.querySelector('button h4')).toBeNull()
    expect(container.querySelector('h4.sub-header-heading > button.sub-header-toggle')).not.toBeNull()
    currentAction = { name: 'BareFlag', type: 'GET', target: '/flags?debug' }
    rerender()
    const flagKey = container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 1 name"]')!
    act(() => { setForEachInput(flagKey, 'verbose') })
    expect(currentAction.target).toBe('/flags?verbose')

    // Rejected parent update (even without CatalogFieldDraftContext) snaps rows back to action.target instead of desyncing.
    rejectUpdates = true
    act(() => { setForEachInput(flagKey, 'blocked') })
    expect(currentAction.target).toBe('/flags?verbose')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 1 name"]')?.value).toBe('verbose')
    rejectUpdates = false

    // Pending Source edits (CatalogFieldDraftContext disabled) block mutations without desyncing local rows.
    rerender()
    act(() => {
      root.render(
        <ReferenceFieldContext.Provider value={{
          scope: {
            items: [{ group: 'parameters', expression: 'param.foo', detail: 'foo' }],
            byExpression: new Map(),
            laterVariables: new Map(),
            parameterNames: new Set(['foo']),
            dataSources: new Map(),
            rowPrefixes: new Map(),
          },
        }}>
          <CatalogFieldDraftContext.Provider value={{
            drafts: {},
            disabled: true,
            sourcePending: true,
            change: noop,
          }}>
            <ActionEditor
              inspector
              action={currentAction}
              index={0}
              parameters={[]}
              onUpdate={onUpdate}
              onAddExtractor={noop}
              onUpdateExtractor={noop}
              onRemoveExtractor={noop}
              onAddAssertion={noop}
              onUpdateAssertion={noop}
              onRemoveAssertion={noop}
              onUpdateHeader={noop}
              onRemoveHeader={noop}
              onUpdateMetadata={noop}
              onRemoveMetadata={noop}
              onBeginParameterEdit={noop}
              methodColor={() => '#000'}
              protocol="http"
              isBrowserScript={false}
              isJmsScript={false}
              isSoapScript={false}
              issues={[]}
              bodyEditor={<div data-testid="inline-body-slot">Inline</div>}
            />
          </CatalogFieldDraftContext.Provider>
        </ReferenceFieldContext.Provider>,
      )
    })
    const remountedQueryToggle = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent?.includes('Query params'))!
    act(() => remountedQueryToggle.click())
    const callsBefore = onUpdate.mock.calls.length
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Query parameter 1 name"]')?.disabled).toBe(true)
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Insert a reference into Query parameter 1 value"]')?.disabled).toBe(true)
    expect(addQueryBtn().disabled).toBe(true)
    const addBodyBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === '+ Add body')!
    expect(addBodyBtn.disabled).toBe(true)
    act(() => {
      addQueryBtn().click()
      addBodyBtn.click()
    })
    expect(onUpdate.mock.calls.length).toBe(callsBefore)
  })

  it('honors initialSection on remount even with stale sectionRequest.seq and only switches on seq increment', () => {
    const noop = () => {}
    const stepAction: ScriptActionDefinition = {
      name: 'ReplayStep',
      type: 'GET',
      target: '/checkout',
    }
    const renderAt = (key: string, initialSection: string, sectionRequest: { section: string; seq: number }) => {
      act(() => {
        root.render(
          <ActionEditor
            key={key}
            inspector
            initialSection={initialSection}
            sectionRequest={sectionRequest}
            action={stepAction}
            index={0}
            parameters={[]}
            onUpdate={noop}
            onAddExtractor={noop}
            onUpdateExtractor={noop}
            onRemoveExtractor={noop}
            onAddAssertion={noop}
            onUpdateAssertion={noop}
            onRemoveAssertion={noop}
            onUpdateHeader={noop}
            onRemoveHeader={noop}
            onUpdateMetadata={noop}
            onRemoveMetadata={noop}
            onBeginParameterEdit={noop}
            methodColor={() => '#000'}
            protocol="http"
            isBrowserScript={false}
            isJmsScript={false}
            isSoapScript={false}
            issues={[]}
          />,
        )
      })
    }

    renderAt('script.actions[1]', 'checks', { section: 'request', seq: 4 })
    const selectedTab = () => container.querySelector('[role="tablist"][aria-label="Action property sections"] [aria-selected="true"]')?.textContent
    expect(selectedTab()).toContain('Correlation & checks')

    renderAt('script.actions[1]', 'checks', { section: 'timing', seq: 5 })
    expect(selectedTab()).toContain('Timing')
  })
})
