import { describe, expect, it } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { buildReferenceScope, stepOutputs, stepsBefore, templateTokens, unresolvedReferences, type InsertionPoint, type ReferenceScope } from './referenceScopeModel'

const step = (name: string, extra: Record<string, unknown> = {}) => ({ name, type: 'GET', target: '/', ...extra })
const extract = (name: string) => ({ extractors: [{ name, type: 'json', expression: '$.id' }] })
const script = (raw: Record<string, unknown>) => ({ name: 's', protocol: 'http', config: {}, actions: [], ...raw }) as unknown as ScriptDefinition
const expressions = (scope: ReferenceScope, group?: string) => scope.items.filter(item => !group || item.group === group).map(item => `${item.expression}${item.mayBeUnset ? '?' : ''}`)

describe('templateTokens', () => {
  it('finds each reference with its root and place', () => {
    expect(templateTokens('/orders/{{ var.id }}?u={{param.user}}')).toEqual([
      { text: '{{ var.id }}', expression: 'var.id', root: 'var', from: 8, to: 20 },
      { text: '{{param.user}}', expression: 'param.user', root: 'param', from: 23, to: 37 },
    ])
  })
})

describe('buildReferenceScope', () => {
  const subject = script({
    parameters: [{ name: 'user', type: 'list', values: ['alice', 'bob'] }],
    data_sources: [{ name: 'cards', type: 'csv', columns: ['number', 'cvv'] }],
    config: { environment: { BASE: 'x' } },
    init: [step('Login', extract('token'))],
    actions: [
      step('Search', extract('order_id')),
      { name: 'Maybe', type: 'control_if', target: '', control: { condition: 'x', steps: [step('Then', extract('coupon'))], else: [step('Else', extract('fallback'))] } },
      { name: 'Lanes', type: 'control_parallel', target: '', control: { branches: [{ name: 'a', steps: [step('A1', extract('lane_a')), step('A2')] }, { name: 'b', steps: [step('B1', extract('lane_b'))] }] } },
      step('Pay', { headers: { Authorization: 'Bearer {{secret.API_KEY}}' } }),
      step('Later', extract('late')),
    ],
  })

  it('offers parameters, data, earlier outputs, environment, secrets and functions before a step', () => {
    const scope = buildReferenceScope(subject, { phase: 'action', actionIndex: 3 })
    expect(expressions(scope, 'parameters')).toEqual(['param.user'])
    expect(scope.items[0].detail).toBe('list parameter · e.g. alice')
    expect(expressions(scope, 'data')).toEqual(['data.cards.number', 'data.cards.cvv'])
    // A value set inside an if may be unset after it; parallel lanes have all run by then.
    expect(expressions(scope, 'steps')).toEqual(['var.token', 'var.order_id', 'var.coupon?', 'var.fallback?', 'var.lane_a', 'var.lane_b'])
    expect(expressions(scope, 'environment')).toEqual(['env.BASE', 'run.id'])
    expect(expressions(scope, 'secrets')).toEqual(['secret.API_KEY'])
    expect(expressions(scope, 'functions')).toContain('fn.uuid')
    expect(scope.byExpression.get('var.token')?.source).toEqual({ phase: 'init', actionIndex: 0, name: 'Login' })
  })

  it('leaves out later steps, the other branch and sibling lanes', () => {
    expect(expressions(buildReferenceScope(subject, { phase: 'init', actionIndex: 0 }), 'steps')).toEqual([])
    // Inside the else branch, the then branch never ran.
    expect(expressions(buildReferenceScope(subject, { phase: 'action', actionIndex: 1, stepPath: ['else[0]'] }), 'steps')).toEqual(['var.token', 'var.order_id'])
    // In lane a, lane b's values are not there; the earlier step in the lane is.
    expect(expressions(buildReferenceScope(subject, { phase: 'action', actionIndex: 2, stepPath: ['branches[0].steps[1]'] }), 'steps')).toEqual(['var.token', 'var.order_id', 'var.coupon?', 'var.fallback?', 'var.lane_a'])
  })

  it('names a live table step’s outputs, columns included', () => {
    expect(stepOutputs({ name: 'Read', type: 'live_table', target: '', params: { alias: 'orders', operation: 'read', result_prefix: 'row', columns: ['status'] } } as never).map(output => output.expression)).toEqual([
      'var.row.status', 'var.row.revision', 'var.row.record_id', 'var.row.record_version', 'var.row.values.status',
    ])
    expect(stepOutputs({ name: 'Token', type: 'http_oauth2_token', target: '', params: {} } as never).map(output => output.expression)).toEqual(['var.access_token'])
  })

  it('counts what a sequence’s requests save as the sequence’s outputs', () => {
    const sequence = { name: 'Group', type: 'http_sequence', target: '', params: { requests: [{ name: 'one', method: 'GET', url: '/1' }, { name: 'two', method: 'GET', url: '/2', extractors: [{ name: 'token', type: 'regex', expression: 't=(\\w+)' }] }] } }
    expect(stepOutputs(sequence as never).map(output => `${output.expression}: ${output.detail}`)).toEqual(['var.token: Saved by a request’s regex extractor'])
    const scope = buildReferenceScope(script({ actions: [sequence, step('Use')] }), { phase: 'action', actionIndex: 1 })
    expect(unresolvedReferences('{{var.token}}', scope)).toEqual([])
  })

  it('lists scenario-bound data aliases and project secrets it is given', () => {
    const scope = buildReferenceScope(script({ actions: [step('A')] }), { phase: 'action', actionIndex: 0 }, { secretNames: ['DB_PASS'], dataAliases: { work: ['id'] } })
    expect(expressions(scope, 'data')).toEqual(['data.work.id'])
    expect(scope.byExpression.get('data.work.id')?.detail).toBe('Column of work, bound by a scenario at run time')
    expect(expressions(scope, 'secrets')).toEqual(['secret.DB_PASS'])
    // An alias no saved scenario binds says so.
    const unbound = buildReferenceScope(script({ actions: [step('A')] }), { phase: 'action', actionIndex: 0 }, { dataAliases: { work: ['id'] }, unboundAliases: new Set(['work']) })
    expect(unbound.byExpression.get('data.work.id')?.detail).toBe('Column of work, no scenario binds it yet')
  })

  it('lists a headered inline source’s columns from its first row', () => {
    const subject = script({
      data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', delimiter: 'comma', first_row_header: true, columns: [], inline_data: 'username,password\nalice,secret' }],
      actions: [step('Pay')],
    })
    const scope = buildReferenceScope(subject, { phase: 'action', actionIndex: 0 })
    expect(expressions(scope, 'data')).toEqual(['data.users.username', 'data.users.password'])
  })

  it('names positional columns for a headerless source without declared columns', () => {
    const subject = script({
      data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', delimiter: 'comma', first_row_header: false, columns: [], inline_data: 'username,password\nalice,secret' }],
      actions: [step('Pay')],
    })
    const scope = buildReferenceScope(subject, { phase: 'action', actionIndex: 0 })
    expect(expressions(scope, 'data')).toEqual(['data.users.col_1', 'data.users.col_2'])
  })

  it('reads a missing first_row_header as no header', () => {
    const subject = script({
      data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', delimiter: 'comma', columns: ['a', 'b'], inline_data: 'username,password\nalice,secret' } as never],
      actions: [step('Pay')],
    })
    const scope = buildReferenceScope(subject, { phase: 'action', actionIndex: 0 })
    expect(expressions(scope, 'data')).toEqual(['data.users.a', 'data.users.b'])
  })
})

describe('buildReferenceScope inside a loop', () => {
  const subject = script({
    data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', delimiter: 'comma', first_row_header: true, columns: [], inline_data: 'email,plan\na@b.test,pro' }],
    actions: [
      { name: 'Each user', type: 'control_loop', target: '', control: { for_each: { source: 'users', var: 'row' }, steps: [step('Inside')] } },
      step('After'),
      { name: 'Three times', type: 'control_loop', target: '', control: { count: 3, steps: [step('Counted')] } },
    ],
  })

  it('offers the row’s columns and loop_index inside a for_each loop', () => {
    const scope = buildReferenceScope(subject, { phase: 'action', actionIndex: 0, stepPath: ['loop[0]'] })
    expect(expressions(scope, 'steps')).toEqual(['var.loop_index', 'var.row.email', 'var.row.plan'])
    expect(unresolvedReferences('{{var.row.email}} {{var.loop_index}} {{var.row.nope}}', scope).map(item => item.message)).toEqual([
      '{{var.row.nope}}: users has no column nope',
    ])
  })

  it('does not offer loop values after the loop', () => {
    const scope = buildReferenceScope(subject, { phase: 'action', actionIndex: 1 })
    expect(expressions(scope, 'steps')).toEqual([])
    expect(unresolvedReferences('{{var.row.email}} {{var.loop_index}}', scope)).toHaveLength(2)
  })

  it('offers only loop_index inside a count loop', () => {
    const scope = buildReferenceScope(subject, { phase: 'action', actionIndex: 2, stepPath: ['loop[0]'] })
    expect(expressions(scope, 'steps')).toEqual(['var.loop_index'])
  })

  it('lets the loop’s own condition read loop_index', () => {
    const scope = buildReferenceScope(subject, { phase: 'action', actionIndex: 2 })
    expect(expressions(scope, 'steps')).toContain('var.loop_index')
  })
})

describe('buildReferenceScope in a sequence request', () => {
  const sequence = (mode?: string) => script({
    actions: [
      step('Login', extract('sid')),
      { name: 'Batch', type: 'http_sequence', target: '', params: { ...(mode ? { execution_mode: mode } : {}), requests: [{ method: 'GET', target: '/a', ...extract('a') }, { method: 'GET', target: '/b', ...extract('b') }, { method: 'GET', target: '/c', ...extract('c') }] } },
      step('Later', extract('late')),
    ],
  })
  const at = { phase: 'action' as const, actionIndex: 1, stepPath: ['requests[1]'] }

  it('sees the steps before its sequence and, in order, the earlier requests', () => {
    const scope = buildReferenceScope(sequence(), at)
    expect(expressions(scope, 'steps')).toEqual(['var.sid', 'var.a'])
    expect(scope.byExpression.get('var.a')!.source).toMatchObject({ actionIndex: 1, stepPath: ['requests[0]'] })
    expect([...scope.laterVariables.keys()].sort()).toEqual(['var.c', 'var.late'])
  })

  it('sees none of a concurrent sequence’s other requests as earlier', () => {
    const scope = buildReferenceScope(sequence('concurrent'), at)
    expect(expressions(scope, 'steps')).toEqual(['var.sid'])
    expect([...scope.laterVariables.keys()].sort()).toEqual(['var.a', 'var.c', 'var.late'])
  })
})

describe('unresolvedReferences', () => {
  const subject = script({
    parameters: [{ name: 'user', type: 'list', values: ['a'] }],
    data_sources: [{ name: 'cards', type: 'csv', columns: ['number'] }],
    actions: [step('Search', extract('order_id')), step('Pay'), step('Later', extract('late'))],
  })
  const scope = buildReferenceScope(subject, { phase: 'action', actionIndex: 1 })

  it('flags a misspelled variable with close names, a later one, an unknown parameter and column', () => {
    const found = unresolvedReferences('{{var.ordr_id}} {{var.late}} {{param.usr}} {{data.cards.cvv}} {{oops.x}} {{var.order_id}} {{var.user}} {{env.X}} {{secret.K}} {{fn.uuid}}', scope)
    expect(found.map(item => item.message)).toEqual([
      '{{var.ordr_id}} is not set by an earlier step',
      '{{var.late}} is set only by a later step (Later)',
      '{{param.usr}} is not a parameter of this script',
      '{{data.cards.cvv}}: cards has no column cvv',
      '{{oops.x}} does not start with var, param, data, env, secret, file, run, fn or fake',
    ])
    expect(found[0].suggestions).toEqual(['var.order_id'])
    expect(found[0].name).toBe('ordr_id')
    expect(found[2].suggestions).toEqual(['param.user'])
  })

  it('flags an unknown column of a headered source', () => {
    const headered = script({
      data_sources: [{ name: 'users', type: 'csv', strategy: 'sequential', delimiter: 'comma', first_row_header: true, columns: [], inline_data: 'username,password\nalice,secret' }],
      actions: [step('Pay')],
    })
    const headeredScope = buildReferenceScope(headered, { phase: 'action', actionIndex: 0 })
    expect(unresolvedReferences('{{data.users.email}} {{data.users.password}}', headeredScope).map(item => item.message)).toEqual([
      '{{data.users.email}}: users has no column email',
    ])
  })

  it('matches data source and for_each source names case-insensitively while preserving declared casing', () => {
    const cased = script({
      data_sources: [{ name: 'Users', type: 'csv', strategy: 'sequential', delimiter: 'comma', first_row_header: true, columns: [], inline_data: 'username,password\nalice,secret' }],
      actions: [
        { name: 'Each', type: 'control_loop', target: '', control: { for_each: { source: 'users', var: 'row' }, steps: [step('Pay')] } },
      ],
    })
    const scope = buildReferenceScope(cased, { phase: 'action', actionIndex: 0, stepPath: ['loop[0]'] })
    expect(expressions(scope, 'data')).toEqual(['data.Users.username', 'data.Users.password'])
    expect(expressions(scope, 'steps')).toEqual(['var.loop_index', 'var.row.username', 'var.row.password'])
    expect(unresolvedReferences('{{data.users.password}} {{var.row.username}} {{data.USERS.email}}', scope).map(item => item.message)).toEqual([
      '{{data.USERS.email}}: USERS has no column email',
    ])
  })
})

describe('stepsBefore', () => {
  const subject = script({
    init: [step('I')],
    actions: [step('A'), { name: 'If', type: 'control_if', target: '', control: { condition: { left: 'x', op: 'exists' }, steps: [step('T1'), step('T2')], else: [step('E1')] } }, step('B')],
    teardown: [step('Z')],
  })
  const names = (point: InsertionPoint) => stepsBefore(subject, point).map(placed => placed.action.name)

  it('counts the steps on the new step’s path, by where it goes', () => {
    expect(names({ phase: 'action', position: 'end' })).toEqual(['I', 'A', 'If', 'T1', 'T2', 'E1', 'B'])
    expect(names({ phase: 'init', position: 'end' })).toEqual(['I'])
    expect(names({ phase: 'action', position: 'before', anchor: { phase: 'action', actionIndex: 1, stepPath: ['then[1]'] } })).toEqual(['I', 'A', 'T1'])
    // After a step, that step and what is inside it count; another branch does not.
    expect(names({ phase: 'action', position: 'after', anchor: { phase: 'action', actionIndex: 1, stepPath: ['then[0]'] } })).toEqual(['I', 'A', 'T1'])
    expect(names({ phase: 'action', position: 'after', anchor: { phase: 'action', actionIndex: 1 } })).toEqual(['I', 'A', 'If', 'T1', 'T2', 'E1'])
    expect(names({ phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 1 } })).toEqual(['I', 'A', 'T1', 'T2'])
    expect(names({ phase: 'action', position: 'before', anchor: { phase: 'action', actionIndex: 0 } })).toEqual(['I'])
    // A sequence's request is not a step: after it means after the step it is in.
    expect(names({ phase: 'action', position: 'after', anchor: { phase: 'action', actionIndex: 0, stepPath: ['requests[1]'] } })).toEqual(['I', 'A'])
  })
})

describe('buildReferenceScope for a linked dataset', () => {
  it('reads a linked dataset\'s columns from its data pool as it is now, else from the saved link', () => {
    const linked = script({
      data_sources: [{ name: 'Customers', type: 'data_pool', pool_id: 'pool-1', pool_name: 'Customer accounts', strategy: 'sequential', columns: ['id', 'removed'] }],
      actions: [step('Pay')],
    })
    const text = '{{data.customers.newcol}} {{data.customers.removed}}'
    // While the data pool is loading or unreadable, the saved list stands.
    const saved = buildReferenceScope(linked, { phase: 'action', actionIndex: 0 })
    expect(expressions(saved, 'data')).toEqual(['data.Customers.id', 'data.Customers.removed'])
    expect(unresolvedReferences(text, saved).map(item => item.message)).toEqual(['{{data.customers.newcol}}: customers has no column newcol'])
    // With the data pool read: a column added in Test data resolves, a removed one is flagged.
    const live = buildReferenceScope(linked, { phase: 'action', actionIndex: 0 }, { linkedColumns: { customers: { columns: ['id', 'newcol'], poolName: 'Accounts now' } } })
    expect(expressions(live, 'data')).toEqual(['data.Customers.id', 'data.Customers.newcol'])
    // The data pool's current name, not the one the link saved.
    expect(live.byExpression.get('data.Customers.newcol')?.detail).toBe('Column of the data pool Accounts now')
    expect(unresolvedReferences(text, live).map(item => item.message)).toEqual(['{{data.customers.removed}}: customers has no column removed'])
    // Only a link takes a data pool's columns.
    const plain = script({ data_sources: [{ name: 'customers', type: 'csv', columns: ['id'] }], actions: [step('Pay')] })
    expect(expressions(buildReferenceScope(plain, { phase: 'action', actionIndex: 0 }, { linkedColumns: { customers: { columns: ['other'], poolName: 'Other' } } }), 'data')).toEqual(['data.customers.id'])
  })
})

describe('secret bound values', () => {
  it('offers each stored secret and its bound values, and flags a bound value the secret lacks', () => {
    const subject = script({ actions: [step('A', { headers: { 'X-User': '{{secret.CRM_LOGIN:username}}' } })] })
    const scope = buildReferenceScope(subject, { phase: 'action', actionIndex: 0 }, {
      secretCatalog: [{ name: 'CRM_LOGIN', boundValues: [{ name: 'username', value: 'svc_load' }, { name: 'domain', value: 'CORP' }] }],
    })
    expect(expressions(scope, 'secrets')).toEqual(['secret.CRM_LOGIN', 'secret.CRM_LOGIN:domain', 'secret.CRM_LOGIN:username'])
    expect(scope.byExpression.get('secret.CRM_LOGIN:username')?.detail).toBe('Bound value · svc_load')
    const found = unresolvedReferences('{{secret.CRM_LOGIN:username}} {{secret.crm.login:tenant}} {{secret.OTHER:username}}', scope)
    expect(found.map(item => item.message)).toEqual(['{{secret.crm.login:tenant}}: secret crm.login has no bound value tenant'])
  })
})

describe('stepsBefore insideSlot and ws_on_message alignment', () => {
  it('scopes insideSlot to the chosen branch or lane without leaking sibling branch outputs', () => {
    const subject = script({
      actions: [
        {
          name: 'Check',
          type: 'control_if',
          target: '',
          control: {
            condition: { op: 'exists', left: '{{var.ok}}' },
            steps: [step('ThenRead')],
            else: [step('ElseRead')],
          },
        },
      ],
    })
    expect(stepsBefore(subject, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 0 }, insideSlot: 'then' }).map(item => item.action.name)).toEqual(['ThenRead'])
    expect(stepsBefore(subject, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 0 }, insideSlot: 'else' }).map(item => item.action.name)).toEqual(['ElseRead'])

    const parallel = script({
      actions: [
        {
          name: 'Fanout',
          type: 'control_parallel',
          target: '',
          control: {
            branches: [
              { name: 'A', steps: [step('ReadA')] },
              { name: 'B', steps: [step('ReadB')] },
            ],
            concurrency: 2,
          },
        },
      ],
    })
    expect(stepsBefore(parallel, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 0 }, insideSlot: 'branches[1].steps' }).map(item => item.action.name)).toEqual(['ReadB'])
    // Omitting insideSlot defaults to the container's primary slot (branches[0], case[0], or default).
    expect(stepsBefore(parallel, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 0 } }).map(item => item.action.name)).toEqual(['ReadA'])

    const switchScript = script({
      actions: [
        {
          name: 'Switch',
          type: 'control_switch',
          target: '',
          control: {
            cases: [
              { condition: { op: 'exists', left: '{{var.a}}' }, steps: [step('Case0Read')] },
              { condition: { op: 'exists', left: '{{var.b}}' }, steps: [step('Case1Read')] },
            ],
            default: [step('DefaultRead')],
          },
        },
      ],
    })
    expect(stepsBefore(switchScript, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 0 } }).map(item => item.action.name)).toEqual(['Case0Read'])
    expect(stepsBefore(switchScript, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 0 }, insideSlot: 'case[1]' }).map(item => item.action.name)).toEqual(['Case1Read'])
    expect(stepsBefore(switchScript, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 0 }, insideSlot: 'default' }).map(item => item.action.name)).toEqual(['DefaultRead'])
  })

  it('uses then[...] segments for ws_on_message callbacks', () => {
    const subject = script({
      protocol: 'websocket',
      actions: [
        {
          name: 'OnMsg',
          type: 'ws_on_message',
          target: '',
          control: { steps: [step('First'), step('Second')] },
        },
      ],
    })
    expect(stepsBefore(subject, { phase: 'action', position: 'after', anchor: { phase: 'action', actionIndex: 0, stepPath: ['then[0]'] } }).map(item => item.action.name)).toEqual(['First'])
  })

  it('defaults insideSlot to requests for http_sequence when omitted', () => {
    const subject = script({
      protocol: 'http',
      actions: [
        step('Prev'),
        {
          name: 'Seq',
          type: 'http_sequence',
          target: '',
          params: { requests: [step('Req1'), step('Req2')] },
        },
      ],
    })
    const omitted = stepsBefore(subject, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 1 } }).map(item => item.action.name)
    const explicit = stepsBefore(subject, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 1 }, insideSlot: 'requests' }).map(item => item.action.name)
    expect(omitted).toEqual(['Prev'])
    expect(omitted).toEqual(explicit)
  })

  it('scopes http_async_start callback variables, request extractors, and uppercase control_if children', () => {
    const subject = script({
      protocol: 'http',
      actions: [
        {
          name: 'Poll',
          type: 'http_async_start',
          target: '',
          params: {
            id: 'poll_1',
            request: {
              name: 'Req',
              type: 'GET',
              method: 'GET',
              target: '/poll',
              extractors: [{ name: 'job_state', type: 'json_path', source: 'body', expression: '$.state' }],
            },
          },
          control: {
            branches: [
              { name: 'on_response', steps: [step('HandleResp')] },
              { name: 'on_body_chunk', steps: [step('HandleChunk')] },
              { name: 'on_request', steps: [step('PrepareReq')] },
            ],
          },
        },
        {
          name: 'UpperIf',
          type: ' CONTROL_IF ',
          target: '',
          control: {
            condition: { op: 'exists', left: '{{var.job_state}}' },
            steps: [step('ThenRead')],
          },
        },
      ],
    })
    const respScope = buildReferenceScope(subject, { phase: 'action', actionIndex: 0, stepPath: ['branches[0].steps[0]'] })
    const respVars = expressions(respScope, 'steps')
    expect(respVars).toContain('var.async_conversation_id')
    expect(respVars).toContain('var.async_response_status')
    expect(respVars).toContain('var.async_response_success')
    expect(respVars).toContain('var.async_response_body')
    expect(respVars).toContain('var.job_state')
    expect(respScope.laterVariables.has('var.job_state')).toBe(false)
    expect(respVars).not.toContain('var.async_chunk')

    const chunkScope = buildReferenceScope(subject, { phase: 'action', actionIndex: 0, stepPath: ['branches[1].steps[0]'] })
    const chunkVars = expressions(chunkScope, 'steps')
    expect(chunkVars).toContain('var.async_conversation_id')
    expect(chunkVars).toContain('var.async_chunk')
    expect(chunkVars).not.toContain('var.async_response_status')
    expect(chunkScope.laterVariables.has('var.job_state')).toBe(true)

    const onReqScope = buildReferenceScope(subject, { phase: 'action', actionIndex: 0, stepPath: ['branches[2].steps[0]'] })
    expect(onReqScope.byExpression.get('var.job_state')?.mayBeUnset).toBe(true)
    expect(onReqScope.laterVariables.has('var.job_state')).toBe(false)

    // pattern: 'once' never re-runs on_request after params.request extractors.
    const onceAsync = script({
      protocol: 'http',
      actions: [{
        ...subject.actions![0],
        params: { ...(subject.actions![0].params as Record<string, unknown>), pattern: 'once' },
      }],
    })
    const onceOnReq = buildReferenceScope(onceAsync, { phase: 'action', actionIndex: 0, stepPath: ['branches[2].steps[0]'] })
    expect(onceOnReq.byExpression.has('var.job_state')).toBe(false)
    expect(onceOnReq.laterVariables.has('var.job_state')).toBe(true)

    expect(stepsBefore(subject, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 0 } }).map(item => item.action.name)).toContain('HandleResp')
    expect(stepsBefore(subject, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 0 } }).map(item => item.action.name)).not.toContain('HandleChunk')

    const afterVars = expressions(buildReferenceScope(subject, { phase: 'action', actionIndex: 1 }), 'steps')
    expect(afterVars).toContain('var.job_state')
    expect(stepsBefore(subject, { phase: 'action', position: 'inside', anchor: { phase: 'action', actionIndex: 1 } }).map(item => item.action.name)).toContain('ThenRead')
  })
})
