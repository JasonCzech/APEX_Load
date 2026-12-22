import { describe, expect, it } from 'vitest'
import { actionBreadcrumb, asyncCallbackStepCountProblem, changedDocumentLines, dedupeAuthorIssues, humanActionType, insertAuthorAction, insertInsideSlotsForAction, isConcurrentHTTPSequenceSlot, validateActionForInsertSlot, validateActionSubtreeForInsertSlot } from './authorExperience'
import { bodyLanguage, bodyTemplateReferences, extractedBodyReferences } from './actionBodyModel'
import { EMPTY_SCRIPT } from './scriptEditorUtils'
import type { ScriptDefinition } from '../types/scripts'

const script: ScriptDefinition = { ...EMPTY_SCRIPT, name: 'Checkout', actions: [
  { name: 'Poll', type: 'control_loop', target: '', control: { count: 2, steps: [{ name: 'Read', type: 'GET', target: '/read' }] } },
  { name: 'Finish', type: 'GET', target: '/finish' },
] }
const added = { name: 'Health', type: 'GET', target: '/health' }

describe('author insertion and navigation', () => {
  it.each(['before', 'after'] as const)('inserts %s a nested step without changing its siblings or loop contract', position => {
    const result = insertAuthorAction(script, added, 'action', position, { phase: 'action', actionIndex: 0, stepPath: ['loop[0]'] })
    expect(result.script.actions[0].control?.steps?.map(a => a.name)).toEqual(position === 'before' ? ['Health', 'Read'] : ['Read', 'Health'])
    expect(result.script.actions[0].control?.count).toBe(2)
    expect(result.script.actions[1]).toEqual(script.actions[1])
    expect(script.actions[0].control?.steps).toHaveLength(1)
    expect(actionBreadcrumb(result.script, result.focus)).toBe('Actions › Poll › Health')
  })
  it('inserts into empty phases and inside a loop, rejecting stale anchors', () => {
    const init = insertAuthorAction(script, added, 'init', 'end')
    expect(init.script.init).toEqual([added])
    expect(init.focus).toMatchObject({ phase: 'init', actionIndex: 0 })
    expect(insertAuthorAction(script, added, 'action', 'inside', { phase: 'action', actionIndex: 0 }).script.actions[0].control?.steps).toHaveLength(2)
    expect(() => insertAuthorAction(script, added, 'action', 'after', { phase: 'action', actionIndex: 9 })).toThrow('Select an action')
    expect(() => insertAuthorAction(script, added, 'action', 'inside', { phase: 'action', actionIndex: 1 })).toThrow('Select a loop')
  })
  it('preserves switch branch conditions when inserting after a branch child', () => {
    const branchScript = { ...script, actions: [{ name: 'Switch', type: 'control_switch', target: '', control: { cases: [{ condition: { op: 'exists', left: '{{var.ready}}' }, steps: [added] }] } }] }
    const result = insertAuthorAction(branchScript, { ...added, name: 'After' }, 'action', 'after', { phase: 'action', actionIndex: 0, stepPath: ['case[0][0]'] })
    expect(result.script.actions[0].control?.cases?.[0].steps).toHaveLength(2)
    expect(result.script.actions[0].control?.cases?.[0].condition).toEqual(branchScript.actions[0].control.cases[0].condition)
  })
})

describe('author diagnostics and body model', () => {
  it('deduplicates matching operation errors while preserving different severities', () => {
    expect(dedupeAuthorIssues([{ id: 'a', title: 'Missing name', severity: 'error' }, { id: 'b', title: 'Validation failed: Missing name', severity: 'error' }, { id: 'c', title: 'Missing name', severity: 'warning' }])).toHaveLength(2)
  })
  it('shows the exact changed region including deletions and empty documents', () => {
    expect(changedDocumentLines('a\nb\nc', 'a\nc')).toEqual({ line: 2, removed: 'b', added: '' })
    expect(changedDocumentLines('', 'new').added).toBe('new')
    expect(changedDocumentLines('same', 'same')).toEqual({ line: 2, removed: '', added: '' })
  })
  it('distinguishes syntax from wire encoding and lists references without resolving secrets', () => {
    expect(bodyLanguage({ ...added, body: '<order/>', headers: { 'Content-Type': 'text/xml' } })).toBe('xml')
    expect(bodyLanguage({ ...added, body: '{"id":1}' })).toBe('json')
    expect(bodyLanguage({ ...added, body: '{"id":1}', body_encoding: 'base64' })).toBe('text')
    expect(bodyTemplateReferences('{{param.id}} {{secret.token}} {{param.id}}')).toEqual(['param.id', 'secret.token'])
  })
})

it('retains identical errors on different actions', () => {
  expect(dedupeAuthorIssues([{ id: 'a', source: 'Actions › First', severity: 'error', title: 'Missing target' }, { id: 'b', source: 'Actions › Second', severity: 'error', title: 'Missing target' }])).toHaveLength(2)
})

it('remaps root and nested breakpoints on insertion without moving other branches', async () => {
  const { remapInsertedBreakpoints } = await import('./authorExperience')
  const breakpoints = [{ phase: 'action', action_index: 0, step_path: ['loop[0]'], condition: 'var.ready == true' }, { phase: 'action', action_index: 0, step_path: ['else[0]'] }, { phase: 'teardown', action_index: 0 }]
  expect(remapInsertedBreakpoints(breakpoints, { phase: 'action', actionIndex: 0, stepPath: ['loop[0]'] })).toEqual([{ ...breakpoints[0], step_path: ['loop[1]'] }, breakpoints[1], breakpoints[2]])
  expect(remapInsertedBreakpoints(breakpoints, { phase: 'action', actionIndex: 0 })[0].action_index).toBe(1)
  expect(breakpoints[0].step_path).toEqual(['loop[0]'])
})

it('shifts a top-level request_index breakpoint only for top-level inserts and shifts nested requests by step_path', async () => {
  const { remapInsertedBreakpoints } = await import('./authorExperience')
  const breakpoints = [{ phase: 'action', action_index: 0, request_index: 1 }, { phase: 'action', action_index: 0, request_index: 0 }]
  expect(remapInsertedBreakpoints(breakpoints, { phase: 'action', actionIndex: 0, stepPath: ['requests[1]'] })).toEqual([{ ...breakpoints[0], request_index: 2 }, breakpoints[1]])
  // Nested inserts must not shift a bare top-level request_index breakpoint.
  expect(remapInsertedBreakpoints(breakpoints, { phase: 'action', actionIndex: 0, stepPath: ['then[0]', 'requests[1]'] })).toEqual(breakpoints)
  expect(remapInsertedBreakpoints(breakpoints, { phase: 'action', actionIndex: 0, stepPath: ['then[0]'] })).toEqual(breakpoints)

  const nestedBreakpoints = [
    { phase: 'action', action_index: 0, step_path: ['then[0]', 'requests[1]'] },
    { phase: 'action', action_index: 0, step_path: ['else[0]', 'requests[1]'] },
  ]
  expect(remapInsertedBreakpoints(nestedBreakpoints, { phase: 'action', actionIndex: 0, stepPath: ['then[0]', 'requests[0]'] })).toEqual([
    { phase: 'action', action_index: 0, step_path: ['then[0]', 'requests[2]'] },
    { phase: 'action', action_index: 0, step_path: ['else[0]', 'requests[1]'] },
  ])
})

it('leaves a bare request_index breakpoint untouched on nested sequence inserts', async () => {
  const { remapInsertedBreakpoints } = await import('./authorExperience')
  const onC = [{ phase: 'action', action_index: 0, request_index: 2 }]
  expect(remapInsertedBreakpoints(onC, { phase: 'action', actionIndex: 0, stepPath: ['else[0]', 'requests[0]'] })).toEqual(onC)
  expect(remapInsertedBreakpoints(onC, { phase: 'action', actionIndex: 0, stepPath: ['then[0]', 'requests[1]'] })).toEqual(onC)
})

it('offers extracted variables from control branches and request sequences without exposing captured values', () => {
  const extracted = { ...added, extractors: [{ name: 'order_id', type: 'jsonpath', source: 'body', expression: '$.id' }] }
  const nested = { ...added, type: 'control_switch', control: { cases: [{ condition: { op: 'exists', left: '{{var.ready}}' }, steps: [extracted] }], default: [{ ...added, type: 'http_sequence', params: { requests: [extracted, { ...added, extractors: [{ name: 'token', type: 'header', source: 'header', expression: 'Authorization' }] }] } }] } }
  expect(extractedBodyReferences([nested])).toEqual(['var.order_id', 'var.token'])
  expect(extractedBodyReferences([])).toEqual([])
})

describe('humanActionType', () => {
  it('formats acronyms in sentence case and strips control_ prefix', () => {
    expect(humanActionType('control_loop')).toBe('Loop')
    expect(humanActionType('control_if')).toBe('If')
    expect(humanActionType('http_sequence')).toBe('HTTP sequence')
    expect(humanActionType('http_oauth2_token')).toBe('HTTP OAuth2 token')
    expect(humanActionType('ws_connect')).toBe('WS connect')
    expect(humanActionType('db_query')).toBe('DB query')
    expect(humanActionType('grpc_unary')).toBe('gRPC unary')
    expect(humanActionType('sapgui_connect')).toBe('SAP GUI connect')
    expect(humanActionType('llm_request')).toBe('LLM request')
  })
})

describe('multi-container insertAuthorAction and slot validation', () => {
  it('inserts inside control_if else, control_switch case/default, control_parallel branches, ws_on_message, and http_sequence', () => {
    const ifScript: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      name: 'If',
      actions: [{ name: 'Check', type: 'control_if', target: '', control: { condition: { op: 'exists', left: '{{var.ok}}' }, steps: [] } }],
    }
    expect(insertInsideSlotsForAction(ifScript.actions[0]).map(s => s.value)).toEqual(['then', 'else'])
    const inElse = insertAuthorAction(ifScript, added, 'action', 'inside', { phase: 'action', actionIndex: 0 }, 'else')
    expect(inElse.script.actions[0].control?.else).toEqual([added])
    expect(inElse.focus.stepPath).toEqual(['else[0]'])

    const switchScript: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      name: 'Switch',
      actions: [{ name: 'Route', type: 'control_switch', target: '', control: { cases: [{ condition: { op: 'exists', left: '{{var.a}}' }, steps: [] }], default: [] } }],
    }
    expect(insertInsideSlotsForAction(switchScript.actions[0]).map(s => s.value)).toEqual(['case[0]', 'default'])
    const inCase = insertAuthorAction(switchScript, added, 'action', 'inside', { phase: 'action', actionIndex: 0 }, 'case[0]')
    expect(inCase.script.actions[0].control?.cases?.[0].steps).toEqual([added])
    expect(inCase.focus.stepPath).toEqual(['case[0][0]'])
    const inDefault = insertAuthorAction(switchScript, added, 'action', 'inside', { phase: 'action', actionIndex: 0 }, 'default')
    expect(inDefault.script.actions[0].control?.default).toEqual([added])
    expect(inDefault.focus.stepPath).toEqual(['default[0]'])

    const parallelScript: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      name: 'Parallel',
      actions: [{ name: 'Fanout', type: 'control_parallel', target: '', control: { branches: [{ name: 'A', steps: [] }, { name: 'B', steps: [] }], concurrency: 2 } }],
    }
    expect(insertInsideSlotsForAction(parallelScript.actions[0]).map(s => s.value)).toEqual(['branches[0].steps', 'branches[1].steps'])
    const inBranch = insertAuthorAction(parallelScript, added, 'action', 'inside', { phase: 'action', actionIndex: 0 }, 'branches[1].steps')
    expect(inBranch.script.actions[0].control?.branches?.[1].steps).toEqual([added])
    expect(inBranch.focus.stepPath).toEqual(['branches[1].steps[0]'])
    expect(inBranch.containerPath).toBe('actions[0].control.branches[1].steps')

    const wsScript: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      name: 'WS',
      protocol: 'websocket',
      actions: [{ name: 'OnMsg', type: 'ws_on_message', target: '', control: { steps: [] } }],
    }
    const inWs = insertAuthorAction(wsScript, { name: 'Send', type: 'ws_send', target: '', body: 'ok' }, 'action', 'inside', { phase: 'action', actionIndex: 0 }, 'then')
    expect(inWs.script.actions[0].control?.steps).toHaveLength(1)
    expect(inWs.focus.stepPath).toEqual(['then[0]'])

    const seqScript: ScriptDefinition = {
      ...EMPTY_SCRIPT,
      name: 'Seq',
      actions: [{ name: 'Group', type: 'http_sequence', target: '', params: { requests: [] } }],
    }
    const inSeq = insertAuthorAction(seqScript, added, 'action', 'inside', { phase: 'action', actionIndex: 0 }, 'requests')
    expect(inSeq.script.actions[0].params?.requests).toEqual([added])
    expect(inSeq.focus.stepPath).toEqual(['requests[0]'])
    expect(inSeq.containerPath).toBe('actions[0].params.requests')
  })

  it('rejects incompatible action types in http_sequence and control_parallel slots', () => {
    const seqRoot = { name: 'Seq', type: 'http_sequence', target: '', params: { requests: [] } }
    expect(validateActionForInsertSlot('GET', seqRoot, 'inside', [], 'requests')).toBeNull()
    expect(validateActionForInsertSlot('llm_request', seqRoot, 'inside', [], 'requests')).toBeNull()
    expect(isConcurrentHTTPSequenceSlot(seqRoot, 'inside', [], 'requests')).toBe(false)
    expect(validateActionForInsertSlot('control_if', seqRoot, 'inside', [], 'requests')).toContain('HTTP sequences can only contain HTTP request actions')
    expect(validateActionSubtreeForInsertSlot({ name: 'Req', type: 'request', target: '/x' }, seqRoot, 'inside', [], 'requests')).toContain('supported HTTP method')
    expect(validateActionSubtreeForInsertSlot({ name: 'Req', type: 'request', method: 'POST', target: '/x' }, seqRoot, 'inside', [], 'requests')).toBeNull()

    const concurrentSeqRoot = { name: 'Fanout', type: 'http_sequence', target: '', params: { execution_mode: 'concurrent', requests: [{ name: 'R1', type: 'GET', target: '/r1' }] } }
    expect(isConcurrentHTTPSequenceSlot(concurrentSeqRoot, 'inside', [], 'requests')).toBe(true)
    expect(isConcurrentHTTPSequenceSlot(concurrentSeqRoot, 'after', ['requests[0]'])).toBe(true)
    expect(validateActionForInsertSlot('GET', concurrentSeqRoot, 'inside', [], 'requests')).toBeNull()
    expect(validateActionForInsertSlot('llm_request', concurrentSeqRoot, 'inside', [], 'requests')).toContain('cannot run inside a concurrent HTTP sequence')
    expect(validateActionForInsertSlot('llm_request', concurrentSeqRoot, 'before', ['requests[0]'])).toContain('cannot run inside a concurrent HTTP sequence')
    expect(validateActionSubtreeForInsertSlot({ name: 'BadTrace', type: 'POST', method: 'TRACE', target: '/x' }, seqRoot, 'inside', [], 'requests')).toContain('supported HTTP method')
    expect(validateActionSubtreeForInsertSlot({ name: 'Mismatch', type: 'POST', method: 'DELETE', target: '/x' }, concurrentSeqRoot, 'inside', [], 'requests')).toContain('matching their method')
    expect(validateActionSubtreeForInsertSlot({ name: 'BodyFile', type: 'POST', target: '/x', body_file: 'payload.json' }, concurrentSeqRoot, 'inside', [], 'requests')).toContain('body_file')
    expect(validateActionSubtreeForInsertSlot({ name: 'WhitespaceBodyFile', type: 'POST', target: '/x', body_file: '   ' }, concurrentSeqRoot, 'inside', [], 'requests')).toContain('body_file')
    expect(validateActionSubtreeForInsertSlot({ name: 'MultipartConflict', type: 'POST', target: '/x', body_multipart: { parts: [] }, body: 'raw' }, seqRoot, 'inside', [], 'requests')).toContain('body_multipart')
    expect(validateActionSubtreeForInsertSlot({ name: 'MultipartConflict', type: 'POST', target: '/x', body_multipart: { parts: [] }, body_encoding: 'base64' }, concurrentSeqRoot, 'inside', [], 'requests')).toContain('body_multipart')
    expect(validateActionSubtreeForInsertSlot({ name: 'MultipartAlone', type: 'POST', target: '/x', body_multipart: { parts: [] } }, concurrentSeqRoot, 'inside', [], 'requests')).toBeNull()
    expect(validateActionSubtreeForInsertSlot({ name: 'ThinkObj', type: 'GET', target: '/x', think_time: { type: 'fixed', mean_ms: 500 } }, concurrentSeqRoot, 'inside', [], 'requests')).toContain('think time must be zero')
    expect(validateActionSubtreeForInsertSlot({ name: 'ThinkNoneWithMean', type: 'GET', target: '/x', think_time: { type: 'none', mean_ms: 500 } }, concurrentSeqRoot, 'inside', [], 'requests')).toContain('think time must be zero')
    expect(validateActionSubtreeForInsertSlot({ name: 'ThinkIgnoredWithMean', type: 'GET', target: '/x', think_time: { type: 'fixed', mean_ms: 500, ignore: true } }, concurrentSeqRoot, 'inside', [], 'requests')).toContain('think time must be zero')
    expect(validateActionSubtreeForInsertSlot({ name: 'HtmlStep', type: 'GET', target: '/x', params: { html_step: { kind: 'link' } } }, concurrentSeqRoot, 'inside', [], 'requests')).toContain('HTML-mode steps')

    const nestedConcurrent = {
      name: 'If',
      type: 'control_if',
      target: '',
      control: { condition: { op: 'exists', left: '{{var.ok}}' }, steps: [concurrentSeqRoot] },
    }
    expect(isConcurrentHTTPSequenceSlot(nestedConcurrent, 'inside', ['then[0]'], 'requests')).toBe(true)

    const parallelRoot = { name: 'Par', type: 'control_parallel', target: '', control: { branches: [{ name: 'A', steps: [] }], concurrency: 1 } }
    expect(validateActionForInsertSlot('GET', parallelRoot, 'inside', [], 'branches[0].steps')).toBeNull()
    expect(validateActionForInsertSlot('rendezvous', parallelRoot, 'inside', [], 'branches[0].steps')).toContain('not permitted inside a parallel branch')
    expect(validateActionForInsertSlot('RENDEZVOUS', parallelRoot, 'inside', [], 'branches[0].steps')).toContain('not permitted inside a parallel branch')
    expect(validateActionForInsertSlot('control_break', parallelRoot, 'inside', [], 'branches[0].steps')).toContain('requires a loop inside the same parallel branch')
    expect(validateActionForInsertSlot('CONTROL_CONTINUE', parallelRoot, 'inside', [], 'branches[0].steps')).toContain('requires a loop inside the same parallel branch')

    // Nested forbidden action inside control_if must be rejected.
    const nestedForbidden = {
      name: 'If',
      type: 'control_if',
      target: '',
      control: { condition: { op: 'exists', left: '{{var.ok}}' }, steps: [{ name: 'Barrier', type: 'RENDEZVOUS', target: '' }] },
    }
    expect(validateActionSubtreeForInsertSlot(nestedForbidden, parallelRoot, 'inside', [], 'branches[0].steps')).toContain('not permitted inside a parallel branch')

    // control_break inside a branch-local control_loop is allowed.
    const nestedLoopBreak = {
      name: 'Loop',
      type: 'control_loop',
      target: '',
      control: { count: 2, steps: [{ name: 'Stop', type: 'control_break', target: '' }] },
    }
    expect(validateActionSubtreeForInsertSlot(nestedLoopBreak, parallelRoot, 'inside', [], 'branches[0].steps')).toBeNull()

    // control_break in a loop's else/outer scope inside parallel branch must still be rejected.
    const nestedIfBreak = {
      name: 'If',
      type: 'control_if',
      target: '',
      control: { condition: { op: 'exists', left: '{{var.ok}}' }, steps: [{ name: 'Stop', type: 'control_break', target: '' }] },
    }
    expect(validateActionSubtreeForInsertSlot(nestedIfBreak, parallelRoot, 'inside', [], 'branches[0].steps')).toContain('requires a loop inside the same parallel branch')

    // Passing insideSlot: 'requests' for a non-http_sequence parent must not apply HTTP sequence rules.
    const ifRoot = {
      name: 'If',
      type: 'control_if',
      target: '',
      control: { condition: { op: 'exists', left: '{{var.ok}}' }, steps: [] },
    }
    expect(validateActionSubtreeForInsertSlot({ name: 'BranchIf', type: 'control_if', target: '' }, ifRoot, 'inside', [], 'requests')).toBeNull()

    // ws_on_message inside control_parallel still enforces branch loopDepth for control_break.
    const wsBreak = {
      name: 'OnMsg',
      type: 'ws_on_message',
      target: '',
      control: { steps: [{ name: 'Stop', type: 'control_break', target: '' }] },
    }
    expect(validateActionSubtreeForInsertSlot(wsBreak, parallelRoot, 'inside', [], 'branches[0].steps')).toContain('requires a loop inside the same parallel branch')
    const wsLoopBreak = {
      name: 'OnMsgLoop',
      type: 'ws_on_message',
      target: '',
      control: { steps: [{ name: 'Loop', type: 'control_loop', target: '', control: { count: 2, steps: [{ name: 'Stop', type: 'control_break', target: '' }] } }] },
    }
    expect(validateActionSubtreeForInsertSlot(wsLoopBreak, parallelRoot, 'inside', [], 'branches[0].steps')).toBeNull()

    // Uppercase/padded container types normalize consistently.
    expect(insertInsideSlotsForAction({ name: 'Seq', type: ' HTTP_SEQUENCE ', target: '' })).toEqual([{ value: 'requests', label: 'Sequence requests' }])
    expect(insertInsideSlotsForAction({ name: 'If', type: 'CONTROL_IF', target: '' })).toEqual([
      { value: 'then', label: 'Then branch' },
      { value: 'else', label: 'Else branch' },
    ])
    expect(insertInsideSlotsForAction({ name: 'OnMsg', type: 'WS_ON_MESSAGE', target: '' })).toEqual([{ value: 'then', label: 'Callback steps' }])
  })

  it('supports http_async_start named callback find-or-create, safety rules, and 64-step limit', () => {
    const asyncAction = {
      name: 'Poll',
      type: 'http_async_start',
      target: '',
      params: { id: 'poll_1', pattern: 'poll', request: { name: 'Req', type: 'GET', method: 'GET', target: '/poll' } },
    }
    expect(insertInsideSlotsForAction(asyncAction)).toEqual([
      { value: 'on_response', label: 'On response' },
      { value: 'on_request', label: 'Before request' },
      { value: 'on_body_chunk', label: 'On body chunk' },
    ])

    const asyncScript: ScriptDefinition = { ...EMPTY_SCRIPT, name: 'Async', actions: [asyncAction] }
    const first = insertAuthorAction(asyncScript, { name: 'Log', type: 'source_message', target: '' }, 'action', 'inside', { phase: 'action', actionIndex: 0 }, 'on_response')
    expect(first.focus.stepPath).toEqual(['branches[0].steps[0]'])
    expect(Object.keys(first.script.actions[0].control!)).toEqual(['branches'])
    expect(first.script.actions[0].control!.branches).toEqual([
      { name: 'on_response', steps: [{ name: 'Log', type: 'source_message', target: '' }] },
    ])

    // Adding a second step to the same callback reuses branch 0; a different callback appends branch 1.
    const second = insertAuthorAction(first.script, { name: 'Stop', type: 'http_async_stop', target: '', params: { id: 'poll_1' } }, 'action', 'inside', { phase: 'action', actionIndex: 0 }, 'on_response')
    expect(second.focus.stepPath).toEqual(['branches[0].steps[1]'])
    const third = insertAuthorAction(second.script, { name: 'Prep', type: 'source_message', target: '' }, 'action', 'inside', { phase: 'action', actionIndex: 0 }, 'on_request')
    expect(third.focus.stepPath).toEqual(['branches[1].steps[0]'])
    expect(third.script.actions[0].control!.branches?.map(b => b.name)).toEqual(['on_response', 'on_request'])

    // Subsequent 'after' insert inside the existing callback branch succeeds.
    const after = insertAuthorAction(third.script, { name: 'AfterLog', type: 'source_message', target: '' }, 'action', 'after', { phase: 'action', actionIndex: 0, stepPath: ['branches[0].steps[0]'] })
    expect(after.focus.stepPath).toEqual(['branches[0].steps[1]'])
    expect(after.script.actions[0].control!.branches![0].steps!.map(s => s.name)).toEqual(['Log', 'AfterLog', 'Stop'])

    // Forbidden action types and unlooped control_break are rejected inside async callbacks.
    for (const forbidden of ['http_async_start', 'http_sync', 'control_parallel', 'rendezvous']) {
      expect(validateActionForInsertSlot(forbidden, asyncAction, 'inside', [], 'on_response')).toContain('not permitted inside an async conversation callback')
    }
    expect(validateActionForInsertSlot('http_async_stop', asyncAction, 'inside', [], 'on_response')).toBeNull()
    expect(validateActionForInsertSlot('control_break', asyncAction, 'inside', [], 'on_response')).toContain('requires a loop inside the same callback')
    expect(validateActionSubtreeForInsertSlot({
      name: 'Loop',
      type: 'control_loop',
      target: '',
      control: { count: 2, steps: [{ name: 'Break', type: 'control_break', target: '' }] },
    }, asyncAction, 'inside', [], 'on_response')).toBeNull()

    // 64-step callback cap is enforced.
    const fullAsync = {
      ...asyncAction,
      control: { branches: [{ name: 'on_response', steps: Array.from({ length: 64 }, (_, i) => ({ name: `S${i}`, type: 'source_message', target: '' })) }] },
    }
    expect(asyncCallbackStepCountProblem(fullAsync, 'inside', [], 'on_response', 1)).toContain('at most 64 steps')
    expect(asyncCallbackStepCountProblem(fullAsync, 'after', ['branches[0].steps[0]'], undefined, 1)).toContain('at most 64 steps')
    expect(validateActionForInsertSlot('source_message', fullAsync, 'inside', [], 'on_response')).toContain('at most 64 steps')

    const fullWs = {
      name: 'OnMsg',
      type: 'ws_on_message',
      target: '',
      control: { steps: Array.from({ length: 64 }, (_, i) => ({ name: `W${i}`, type: 'ws_send', target: 'x' })) },
    }
    expect(asyncCallbackStepCountProblem(fullWs, 'inside', [], 'then', 1)).toContain('WebSocket message callback can hold at most 64 steps')
    expect(asyncCallbackStepCountProblem(fullWs, 'after', ['then[0]'], undefined, 1)).toContain('WebSocket message callback can hold at most 64 steps')
    // Top-level siblings before/after a full ws_on_message are phase siblings, not callback children.
    expect(asyncCallbackStepCountProblem(fullWs, 'after', [], undefined, 1)).toBeNull()
    expect(asyncCallbackStepCountProblem(fullWs, 'before', undefined, undefined, 2)).toBeNull()
    expect(validateActionForInsertSlot('GET', fullWs, 'after', [])).toBeNull()
  })

  it('throws a domain error instead of TypeError on stale stepPath for a leaf action', () => {
    const leafScript: ScriptDefinition = { ...EMPTY_SCRIPT, name: 'Leaf', actions: [{ name: 'Get', type: 'GET', target: '/' }] }
    expect(() => insertAuthorAction(leafScript, added, 'action', 'after', { phase: 'action', actionIndex: 0, stepPath: ['requests[0]'] }))
      .toThrow('The selected insertion point no longer exists.')
    expect(() => insertAuthorAction(leafScript, added, 'action', 'after', { phase: 'action', actionIndex: 0, stepPath: ['then[0]'] }))
      .toThrow('The selected insertion point no longer exists.')
  })
})
