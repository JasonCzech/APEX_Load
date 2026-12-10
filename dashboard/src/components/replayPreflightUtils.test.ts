import { describe, expect, it } from 'vitest'

import type { ReplayPreflight, ScriptActionDefinition, ScriptDefinition } from '../types/scripts'
import {
  actionTemplateVariableNames,
  buildLocalReplayPreflight,
  reconcileReplayPreflightSecretStatus,
  replayBlockingKinds,
  replayPreflightStatusLabel,
  replayReviewGateIssues,
  withRefusedReviewGates,
} from './replayPreflightUtils'
import { linkedReplayReads, withLinkedDataPoolChecks, withoutRereadLinkedDataPoolChecks } from './linkedDataPoolReplay'

interface ReadinessParityCase {
  name: string
  script: ScriptDefinition
  preflight: ReplayPreflight
}

// Synthetic enterprise drafts and the preflight the server builds for each
// (pkg/internal/importreview TestReadinessParityFixtureIsFresh writes them).
async function readinessParityCases(): Promise<ReadinessParityCase[]> {
  // @ts-expect-error Vitest runs in Node, while the dashboard app intentionally omits Node types.
  const { readFileSync } = await import('node:fs')
  return JSON.parse(readFileSync(new URL('../../../pkg/internal/importreview/testdata/readiness_parity.json', import.meta.url), 'utf8') as string)
}

const baseScript: ScriptDefinition = {
  name: 'API Smoke',
  version: '1.0.0',
  protocol: 'http',
  config: { base_url: 'https://api.example.com' },
  actions: [
    {
      name: 'Get profile',
      type: 'GET',
      method: 'GET',
      target: '/profile',
    },
  ],
}

describe('buildLocalReplayPreflight', () => {
  it('does not ask a linked data pool for rows, but names a link to choose again', () => {
    const linked = (poolId: string): ScriptDefinition => ({
      ...baseScript,
      data_sources: [{ name: 'customers', type: 'data_pool', pool_id: poolId, pool_name: 'Customers', strategy: 'sequential', first_row_header: false }],
    })
    const ready = buildLocalReplayPreflight(linked('pool-1'))
    expect(ready.data_source_issues || []).toEqual([])
    expect((ready.warnings || []).join(' ')).not.toContain('needs a file path or inline data')
    const unresolved = buildLocalReplayPreflight(linked(''))
    expect(unresolved.data_source_issues).toContain('Data source customers links a data pool that must be chosen again.')
  })

  it('says before a replay which data pool rows each link reads, and refuses a missing, archived or empty one once', () => {
    const linked = (poolId: string, strategy = 'sequential'): ScriptDefinition => ({
      ...baseScript,
      data_sources: [{ name: 'Customers ', type: 'data_pool', pool_id: poolId, pool_name: 'Customers', strategy, first_row_header: false }],
    })
    const pools = new Map([
      ['pool-ready', { name: 'Customer accounts', archived: false, activeRows: 1204 }],
      ['pool-archived', { name: 'Customer accounts', archived: true, activeRows: 1204 }],
      // Every row consumed: the stored count does not matter, the active one does.
      ['pool-empty', { name: 'Customer accounts', archived: false, activeRows: 0 }],
      ['pool-gone', null],
    ])
    const ready = buildLocalReplayPreflight(linked('pool-ready'), undefined, pools)
    expect(ready.valid).toBe(true)
    expect(ready.checks?.find(check => check.id === 'linked-data-pool:Customers ')).toEqual({
      id: 'linked-data-pool:Customers ', label: 'Data pool for "Customers "', status: 'pass',
      detail: 'Data pool Customer accounts, 1,204 rows, first row for a single iteration.',
    })
    expect(buildLocalReplayPreflight(linked('pool-ready', 'random'), undefined, pools).checks?.find(check => check.id === 'linked-data-pool:Customers ')?.detail)
      .toBe('Data pool Customer accounts, 1,204 rows, a random row for a single iteration.')
    for (const [poolId, problem] of [
      ['pool-archived', 'Data source Customers links the data pool Customer accounts, which is archived.'],
      ['pool-empty', 'Data source Customers links the data pool Customer accounts, which has no active rows.'],
      ['pool-gone', 'Data source Customers links a data pool that is not in this project; choose another data pool.'],
      ['', 'Data source Customers links a data pool that must be chosen again.'],
    ] as const) {
      const refused = buildLocalReplayPreflight(linked(poolId), undefined, pools)
      expect(refused.valid).toBe(false)
      expect(refused.data_source_issues).toEqual([problem])
      expect(refused.checks?.find(check => check.id === 'linked-data-pool:Customers ')).toMatchObject({ status: 'fail', detail: problem })
      // Said once: not again in the data sources check or the warnings.
      expect(refused.checks?.find(check => check.id === 'data_sources')?.detail).not.toContain(problem)
      expect(refused.warnings || []).not.toContain(problem)
    }
    // A data pool whose read failed (no entry) is left to the controller.
    expect(buildLocalReplayPreflight(linked('pool-unread'), undefined, pools).valid).toBe(true)
    // Before the reads land, only a link to choose again is known.
    expect(buildLocalReplayPreflight(linked('pool-gone')).valid).toBe(true)
  })

  it('adds the linked checks to a controller preflight, which wins for a dataset it judges', () => {
    const script: ScriptDefinition = {
      ...baseScript,
      data_sources: [
        { name: 'users', type: 'data_pool', pool_id: 'pool-archived', pool_name: 'Users', strategy: 'sequential', first_row_header: false },
        { name: 'orders', type: 'data_pool', pool_id: 'pool-orders', pool_name: 'Orders', strategy: 'sequential', first_row_header: false },
      ],
    }
    const reads = linkedReplayReads(script, new Map([
      ['pool-archived', { name: 'Users', archived: true, activeRows: 3 }],
      ['pool-orders', { name: 'Orders', archived: false, activeRows: 2 }],
    ]))
    const server: ReplayPreflight = { valid: true, action_count: 1, expected_action_count: 1, data_source_count: 2, parameter_count: 0, browser_required: false, checks: [{ id: 'validation', label: 'Script validation', status: 'pass', detail: 'Ready' }] }
    // A Recheck answer that does not judge links still shows them and refuses the archived one.
    const merged = withLinkedDataPoolChecks(server, reads)
    expect(merged.valid).toBe(false)
    expect(merged.checks?.map(check => check.id)).toEqual(['validation', 'linked-data-pool:users', 'linked-data-pool:orders'])
    expect(merged.data_source_issues).toEqual(['Data source users links the data pool Users, which is archived.'])
    // The controller's own check for a dataset wins.
    const judged = withLinkedDataPoolChecks({ ...server, checks: [...server.checks!, { id: 'linked-data-pool:users', label: 'Data pool for "users"', status: 'pass', detail: 'Replay reads all 3 rows of the data pool "Users".' }] }, reads)
    expect(judged.valid).toBe(true)
    expect(judged.checks?.filter(check => check.id === 'linked-data-pool:users')).toHaveLength(1)
    expect(judged.checks?.find(check => check.id === 'linked-data-pool:users')?.detail).toBe('Replay reads all 3 rows of the data pool "Users".')

  })

  it('keeps the controller\'s verdict on a dataset and leads a passing check with the editor\'s row detail', () => {
    const script: ScriptDefinition = {
      ...baseScript,
      data_sources: [
        { name: 'customers', type: 'data_pool', pool_id: 'pool-c', pool_name: 'Customer accounts', strategy: 'sequential', first_row_header: false },
        { name: 'orders', type: 'data_pool', pool_id: 'pool-o', pool_name: 'Orders', strategy: 'random', first_row_header: false },
        { name: 'users', type: 'data_pool', pool_id: 'pool-u', pool_name: 'Users', strategy: 'sequential', first_row_header: false },
      ],
    }
    const reads = linkedReplayReads(script, new Map([
      ['pool-c', { name: 'Customer accounts', archived: false, activeRows: 1204 }],
      ['pool-o', { name: 'Orders', archived: false, activeRows: 20000 }],
      ['pool-u', { name: 'Users', archived: false, activeRows: 0 }],
    ]))
    const generic = 'Replay reads the first active rows of the data pool "Customer accounts" (up to 10,000) when it starts, and checks the columns the script reads then.'
    const sampled = 'data source "orders": replay used the first 10,000 of 20,000 rows of the data pool "Orders"'
    const validated: ReplayPreflight = {
      valid: true, action_count: 1, expected_action_count: 1, data_source_count: 3, parameter_count: 0, browser_required: false,
      checks: [
        { id: 'linked-data-pool:customers', label: 'Data pool for "customers"', status: 'pass', detail: generic },
        { id: 'linked-data-pool:orders', label: 'Data pool for "orders"', status: 'warn', detail: sampled },
        // The editor read this one as empty; the controller's pass stands as written.
        { id: 'linked-data-pool:users', label: 'Data pool for "users"', status: 'pass', detail: 'Replay reads all 3 rows of the data pool "Users".' },
      ],
    }
    const shown = withLinkedDataPoolChecks(validated, reads)
    expect(shown.valid).toBe(true)
    expect(shown.data_source_issues).toBeUndefined()
    expect(shown.checks).toEqual([
      { id: 'linked-data-pool:customers', label: 'Data pool for "customers"', status: 'pass', detail: `Data pool Customer accounts, 1,204 rows, first row for a single iteration. ${generic}` },
      { id: 'linked-data-pool:orders', label: 'Data pool for "orders"', status: 'warn', detail: sampled },
      { id: 'linked-data-pool:users', label: 'Data pool for "users"', status: 'pass', detail: 'Replay reads all 3 rows of the data pool "Users".' },
    ])
    // Running it through again changes nothing.
    expect(withLinkedDataPoolChecks(shown, reads)).toBe(shown)
    // A controller fail keeps its verdict and words.
    const refused = withLinkedDataPoolChecks({ ...validated, valid: false, checks: [{ id: 'linked-data-pool:customers', label: 'Data pool for "customers"', status: 'fail', detail: 'data source "customers" links the data pool "Customer accounts", which has no active rows' }] }, reads.slice(0, 1))
    expect(refused.valid).toBe(false)
    expect(refused.checks).toEqual([{ id: 'linked-data-pool:customers', label: 'Data pool for "customers"', status: 'fail', detail: 'data source "customers" links the data pool "Customer accounts", which has no active rows' }])
  })

  it('leaves a dataset the controller judged, refused or not, to its own check', () => {
    const named = (name: string): ScriptDefinition => ({
      ...baseScript,
      data_sources: [{ name, type: 'data_pool', pool_id: 'pool-archived', pool_name: 'Users', strategy: 'sequential', first_row_header: false }],
    })
    const pools = new Map([['pool-archived', { name: 'Users', archived: true, activeRows: 3 }]])
    const base: ReplayPreflight = { valid: false, action_count: 1, expected_action_count: 1, data_source_count: 1, parameter_count: 0, browser_required: false, checks: [] }
    // The controller's check id is the dataset's name as stored, spaces included.
    const refusal = 'data source "Customers " links the data pool "Users", which is archived'
    const judged = withLinkedDataPoolChecks({ ...base, issues: [refusal], checks: [{ id: 'linked-data-pool:Customers ', label: 'Data pool for "Customers "', status: 'fail', detail: refusal }] }, linkedReplayReads(named('Customers '), pools))
    expect(judged.checks?.map(check => check.detail)).toEqual([refusal])
    expect(judged.data_source_issues).toBeUndefined()
    // An older controller that names no check: the editor's own check and blocker stand.
    const older = withLinkedDataPoolChecks({ ...base, issues: [refusal] }, linkedReplayReads(named('Customers '), pools))
    expect(older.checks?.map(check => check.id)).toEqual(['linked-data-pool:Customers '])
    expect(older.data_source_issues).toEqual(['Data source Customers links the data pool Users, which is archived.'])
  })

  it('drops a stored preflight\'s verdicts on the linked datasets the editor read again, with what they added, and keeps the rest', () => {
    const script: ScriptDefinition = {
      ...baseScript,
      data_sources: [
        { name: 'customers', type: 'data_pool', pool_id: 'pool-c', pool_name: 'Customer accounts', strategy: 'sequential', first_row_header: false },
        { name: 'orders', type: 'data_pool', pool_id: 'pool-o', pool_name: 'Orders', strategy: 'sequential', first_row_header: false },
        { name: 'users', type: 'data_pool', pool_id: 'pool-u', pool_name: 'Users', strategy: 'sequential', first_row_header: false },
      ],
    }
    const archived = 'data source "customers" links the data pool "Customer accounts", which is archived'
    const unread = 'data source "users": its data pool could not be read; try again'
    const check = (name: string, status: string, detail: string) => ({ id: `linked-data-pool:${name}`, label: `Data pool for "${name}"`, status, detail })
    // As a validation answers: each refused link is an issue, a data source issue, and its check's detail.
    const stored: ReplayPreflight = {
      valid: false, action_count: 1, expected_action_count: 1, data_source_count: 3, parameter_count: 0, browser_required: false,
      issues: [archived, unread], data_source_issues: [archived, unread], warnings: ['a warning'],
      checks: [
        { id: 'validation', label: 'Script validation', status: 'pass', detail: 'Ready' },
        { id: 'data_sources', label: 'Data source readiness', status: 'fail', detail: `${archived}; ${unread}` },
        check('customers', 'fail', archived),
        check('orders', 'pass', 'Replay reads the first active rows of the data pool "Orders".'),
        check('users', 'fail', unread),
      ],
    }
    // The editor read two of the three again: restored, and emptied. The third it could not read.
    const reads = linkedReplayReads(script, new Map([
      ['pool-c', { name: 'Customer accounts', archived: false, activeRows: 1204 }],
      ['pool-o', { name: 'Orders', archived: false, activeRows: 0 }],
    ]))
    const dropped = withoutRereadLinkedDataPoolChecks(stored, reads)
    expect(dropped.checks).toEqual([
      { id: 'validation', label: 'Script validation', status: 'pass', detail: 'Ready' },
      { id: 'data_sources', label: 'Data source readiness', status: 'fail', detail: unread },
      check('users', 'fail', unread),
    ])
    // The dataset the editor could not read keeps the controller's refusal, which still refuses the start.
    expect(dropped).toMatchObject({ valid: false, issues: [unread], data_source_issues: [unread], warnings: ['a warning'] })
    // The editor's newer reads then stand: the restored data pool passes, the emptied one is refused.
    const shown = withLinkedDataPoolChecks(dropped, reads)
    expect(shown.checks?.slice(3)).toEqual([
      check('customers', 'pass', 'Data pool Customer accounts, 1,204 rows, first row for a single iteration.'),
      check('orders', 'fail', 'Data source orders links the data pool Orders, which has no active rows.'),
    ])
    expect(shown.data_source_issues).toEqual([unread, 'Data source orders links the data pool Orders, which has no active rows.'])
    expect(shown.valid).toBe(false)

    // Every refusal read again and cleared: the preflight is valid again, and the data source check says so.
    const all = linkedReplayReads(script, new Map([
      ['pool-c', { name: 'Customer accounts', archived: false, activeRows: 1204 }],
      ['pool-o', { name: 'Orders', archived: false, activeRows: 5 }],
      ['pool-u', { name: 'Users', archived: false, activeRows: 2 }],
    ]))
    const cleared = withoutRereadLinkedDataPoolChecks(stored, all)
    expect(cleared).toMatchObject({ valid: true, issues: [], data_source_issues: [] })
    expect(cleared.checks).toEqual([
      { id: 'validation', label: 'Script validation', status: 'pass', detail: 'Ready' },
      { id: 'data_sources', label: 'Data source readiness', status: 'warn', detail: '3 data sources ready' },
    ])
    expect(withLinkedDataPoolChecks(cleared, all).valid).toBe(true)
    // Anything else that refuses the start still does: a blocking variable, another failing check, another issue.
    expect(withoutRereadLinkedDataPoolChecks({ ...stored, blocking_variables: ['token'] }, all).valid).toBe(false)
    expect(withoutRereadLinkedDataPoolChecks({ ...stored, checks: [...stored.checks!, { id: 'secrets', label: 'Secret bindings', status: 'fail', detail: 'Missing: API_KEY' }] }, all).valid).toBe(false)
    expect(withoutRereadLinkedDataPoolChecks({ ...stored, issues: [archived, unread, 'config.kafka.brokers is required when mock mode is disabled'] }, all)).toMatchObject({ valid: false, issues: ['config.kafka.brokers is required when mock mode is disabled'] })
    // Only passes dropped: nothing else changes. No linked check for a dataset read again: the same object.
    const passing: ReplayPreflight = { ...stored, valid: true, issues: [], data_source_issues: [], checks: [stored.checks![0], check('orders', 'pass', 'Replay reads all 3 rows of the data pool "Orders".')] }
    expect(withoutRereadLinkedDataPoolChecks(passing, all)).toEqual({ ...passing, checks: [stored.checks![0]] })
    expect(withoutRereadLinkedDataPoolChecks(stored, [])).toBe(stored)
  })

  it('refuses a database driver this build does not link, as the server preflight does', () => {
    const database = (driver: string): ScriptDefinition => ({
      name: 'orders', version: '1.0', protocol: 'database',
      config: { base_url: '', database: { driver, dsn: 'DSN=orders' } },
      actions: [{ name: 'select', type: 'db_query', target: 'SELECT 1' }],
    })
    for (const driver of ['odbc', 'oracle', 'MySQL']) {
      const preflight = buildLocalReplayPreflight(database(driver))
      expect(preflight.valid).toBe(false)
      const check = preflight.checks?.find(item => item.id === 'database_driver')
      expect(check).toMatchObject({ label: 'Database driver', status: 'fail' })
      expect(check?.detail).toContain(`config.database.driver "${driver}" is not included in this build; choose postgres or sqlite`)
      expect(preflight.issues).toContain(`config.database.driver "${driver}" is not included in this build; choose postgres or sqlite`)
    }
    for (const driver of ['postgres', 'sqlite', 'sqlite3']) {
      const preflight = buildLocalReplayPreflight(database(driver))
      expect(preflight.valid).toBe(true)
      expect(preflight.checks?.find(item => item.id === 'database_driver')).toMatchObject({ status: 'pass', detail: 'The database driver is included in this build.' })
    }
    expect(buildLocalReplayPreflight(baseScript).checks?.some(item => item.id === 'database_driver')).toBe(false)
  })

  it('names a secret only an inactive proxy credential uses instead of claiming none is referenced', () => {
    const script: ScriptDefinition = {
      ...baseScript,
      config: {
        ...baseScript.config,
        http: { proxy_mode: 'system', proxy: { password: '{{secret.PROXY_PW}}' } },
        browser: { proxy: { password: '{{secret.BROWSER_PW}}' } },
      },
    }
    const preflight = buildLocalReplayPreflight(script)
    const secrets = preflight.checks?.find(check => check.id === 'secrets')
    expect(preflight.required_secrets).toEqual([])
    expect(secrets?.status).toBe('pass')
    expect(secrets?.detail).toBe('No required project secrets. Not needed for the current Proxy mode: PROXY_PW; Not needed without a browser proxy server: BROWSER_PW')
    const reconciled = reconcileReplayPreflightSecretStatus(preflight, [], true, false, new Map(), script)
    expect(reconciled.checks?.find(check => check.id === 'secrets')?.detail).toBe(secrets?.detail)
    expect(buildLocalReplayPreflight(baseScript).checks?.find(check => check.id === 'secrets')?.detail).toBe('No project secret references detected.')
  })

  it('reports durable execution blockers as replay-blocking readiness failures', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      actions: [{
        ...baseScript.actions[0],
        metadata: {
          execution_blocker: 'credential_parameter_source_redacted',
        },
      }],
    })

    expect(preflight.valid).toBe(false)
    expect(preflight.issues).toEqual([
      'actions[0] "Get profile": execution blocker credential_parameter_source_redacted blocks replay until the imported behavior is resolved',
    ])
    expect(preflight.checks?.find(check => check.id === 'review_gates')).toMatchObject({
      status: 'fail',
      detail: expect.stringContaining('credential_parameter_source_redacted'),
    })
    expect(replayPreflightStatusLabel(preflight)).toBe('Needs attention')
  })

  it('names the headers an import left out, as the server does', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      actions: [{
        ...baseScript.actions[0],
        metadata: {
          execution_blocker: 'import_review_required',
          import_header_fidelity: {
            version: 1,
            omitted_occurrences: [
              { source_index: 0, name: 'X-Bad', reason_code: 'http_header_invalid_value' },
              // A marker from before headers were named names nothing.
              { source_index: 1, name: '<header>', reason_code: 'http_header_invalid_value' },
              { source_index: 2, name: 'X-Bad', reason_code: 'http_header_duplicate_singleton_header' },
            ],
          },
        },
      }],
    })

    expect(preflight.issues).toEqual([
      'actions[0] "Get profile": execution blocker import_review_required (1 header left out: X-Bad) blocks replay until the imported behavior is resolved',
    ])

    const mixed = buildLocalReplayPreflight({
      ...baseScript,
      actions: [{
        ...baseScript.actions[0],
        metadata: {
          execution_blocker: 'import_review_required',
          import_review: { reason_codes: ['http_header_invalid_value', 'http_version_not_preserved'] },
          import_header_fidelity: { version: 1, omitted_occurrences: [{ source_index: 0, name: 'X-Bad', reason_code: 'http_header_invalid_value' }] },
        },
      }],
    })
    expect(mixed.issues).toEqual([
      'actions[0] "Get profile": execution blocker import_review_required (other review and 1 header left out: X-Bad) blocks replay until the imported behavior is resolved',
    ])
  })

  it('finds execution blockers throughout sequence and deeply nested control surfaces', () => {
    let nested: ScriptActionDefinition = {
      name: 'Deep blocked request',
      type: 'GET',
      method: 'GET',
      target: '/deep',
      metadata: { execution_blocker: 'deep_import_gate' },
    }
    for (let depth = 0; depth < 33; depth += 1) {
      nested = {
        name: `Loop ${depth}`,
        type: 'control_loop',
        target: '',
        control: { steps: [nested], count: 1 },
      }
    }
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      actions: [
        nested,
        {
          name: 'Sequence',
          type: 'http_sequence',
          target: '',
          params: {
            requests: [{
              name: 'Blocked child',
              type: 'GET',
              target: '/child',
              metadata: { execution_blockers: ['second_gate', 'first_gate'] },
            }],
          },
        },
      ],
    })

    expect(preflight.valid).toBe(false)
    expect(preflight.issues).toEqual(expect.arrayContaining([
      expect.stringContaining('deep_import_gate'),
      'actions[1].params.requests[0] "Blocked child": execution blocker first_gate, second_gate blocks replay until the imported behavior is resolved',
    ]))
  })

  it('mirrors durable importer and browser review-policy gates', () => {
    const durable = buildLocalReplayPreflight({
      ...baseScript,
      actions: [{
        ...baseScript.actions[0],
        metadata: { review_gate: 'bruno_missing_variables' },
      }],
    })
    expect(durable.valid).toBe(false)
    expect(durable.issues).toEqual([
      'actions[0] "Get profile": review-required action blocks replay until review metadata is removed',
    ])

    const browserAction: ScriptActionDefinition = {
      name: 'Evaluate imported JavaScript',
      type: 'BROWSER_EVALUATE_JS',
      target: 'document.title',
      metadata: { review_gate: 'javascript' },
    }
    const blocked = buildLocalReplayPreflight({
      ...baseScript,
      protocol: 'browser',
      config: {
        base_url: 'https://app.example.com',
        browser: { review_policy: { allow_reviewed_javascript: false } },
      },
      actions: [browserAction],
    })
    expect(blocked.valid).toBe(false)
    expect(blocked.issues).toEqual([
      'actions[0] "Evaluate imported JavaScript": review-gated JavaScript requires config.browser.review_policy.allow_reviewed_javascript=true before replay',
    ])

    const allowed = buildLocalReplayPreflight({
      ...baseScript,
      protocol: 'browser',
      config: {
        base_url: 'https://app.example.com',
        browser: { review_policy: { allow_reviewed_javascript: true } },
      },
      actions: [browserAction],
    })
    expect(allowed.valid).toBe(true)
    expect(allowed.issues).toEqual([])
  })

  it('uses seeded variables and parameters as available replay variables', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      parameters: [
        {
          name: 'user_id',
          type: 'file',
          data_source: 'users',
          column: 'id',
        },
      ],
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          path: '',
          inline_data: 'id\n42',
          strategy: 'sequential',
          first_row_header: true,
        },
      ],
      actions: [
        {
          name: 'Get user',
          type: 'GET',
          method: 'GET',
          target: '/users/{{var.account_id}}/{{var.user_id}}/{{param.user_id}}/{{data.users.id}}',
          headers: { Authorization: 'Bearer {{secret.API_TOKEN}}' },
        },
      ],
    }, { account_id: 'acct-1' })

    expect(preflight.valid).toBe(true)
    expect(preflight.missing_variables).toEqual([])
    expect(preflight.required_secrets).toEqual(['API_TOKEN'])
    expect(preflight.missing_secrets).toEqual(['API_TOKEN'])
    expect(preflight.checks?.find(check => check.id === 'secrets')?.status).toBe('warn')
  })

  it('detects project secret references in script configuration without treating env values as project secrets', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      config: {
        base_url: 'https://api.example.com',
        http: {
          auth: {
            type: 'basic',
            username: '{{env.API_USERNAME}}',
            password: '{{secret.LOGIN_PASSWORD}}',
          },
        },
      },
    })

    expect(preflight.required_secrets).toEqual(['LOGIN_PASSWORD'])
    expect(preflight.missing_secrets).toEqual(['LOGIN_PASSWORD'])
  })

  it('collects dedicated logical secret fields while excluding provenance and review-only actions', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      config: {
        ...baseScript.config,
        database: { dsn_secret: 'database.dsn' },
      },
      metadata: {
        import: {
          source: 'fixture',
          preserved: { source_secret: '{{secret.PROVENANCE_ONLY}}' },
        },
      },
      actions: [
        ...baseScript.actions,
        {
          name: 'Source review',
          type: 'source_review',
          target: '{{secret.REVIEW_ONLY}}',
          params: { dsn_secret: 'REVIEW_DSN' },
        },
      ],
    })

    expect(preflight.required_secrets).toEqual(['DATABASE_DSN'])
  })

  it('uses authoritative project status so configured references are not shown as missing', () => {
    const local = buildLocalReplayPreflight({
      ...baseScript,
      actions: [{
        ...baseScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.API_TOKEN}}' },
      }],
    })

    const reconciled = reconcileReplayPreflightSecretStatus(local, [
      { name: 'API_TOKEN', configured: true },
    ], true)

    expect(reconciled.required_secrets).toEqual(['API_TOKEN'])
    expect(reconciled.missing_secrets).toEqual([])
    expect(reconciled.checks?.find(check => check.id === 'secrets')).toMatchObject({
      status: 'pass',
      detail: '1 project secret configured.',
    })
  })

  it('makes authoritative missing project secrets a blocking preflight prerequisite', () => {
    const local = buildLocalReplayPreflight({
      ...baseScript,
      actions: [{
        ...baseScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.API_TOKEN}}' },
      }],
    })

    const reconciled = reconcileReplayPreflightSecretStatus(local, [
      { name: 'API_TOKEN', configured: false },
    ], true)

    expect(reconciled.valid).toBe(false)
    expect(reconciled.missing_secrets).toEqual(['API_TOKEN'])
    expect(reconciled.checks?.find(check => check.id === 'secrets')).toMatchObject({
      status: 'fail',
      detail: 'Configure missing project secret: API_TOKEN.',
    })
  })

  it('names a missing secret by its display name, keeping the exact name in missing_secrets', () => {
    const local = buildLocalReplayPreflight({
      ...baseScript,
      actions: [{
        ...baseScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.API_TOKEN_84921F7A1055}}' },
      }],
    })

    const reconciled = reconcileReplayPreflightSecretStatus(local, [
      { name: 'API_TOKEN_84921F7A1055', configured: false },
    ], true, false, new Map([['API_TOKEN_84921F7A1055', 'API_TOKEN']]))

    expect(reconciled.missing_secrets).toEqual(['API_TOKEN_84921F7A1055'])
    expect(reconciled.checks?.find(check => check.id === 'secrets')).toMatchObject({
      status: 'fail',
      detail: 'Configure missing project secret: API_TOKEN.',
    })
  })

  it('does not claim draft references are missing before the project-scoped status probe completes', () => {
    const local = buildLocalReplayPreflight({
      ...baseScript,
      actions: [{
        ...baseScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.API_TOKEN}}' },
      }],
    })

    const checking = reconcileReplayPreflightSecretStatus(local, [], false)

    expect(checking.valid).toBe(false)
    expect(checking.missing_secrets).toEqual([])
    expect(checking.checks?.find(check => check.id === 'secrets')?.detail).toBe('Checking project secret configuration…')
  })

  it('distinguishes an unavailable project status probe from a missing secret', () => {
    const local = buildLocalReplayPreflight({
      ...baseScript,
      actions: [{
        ...baseScript.actions[0],
        headers: { Authorization: 'Bearer {{secret.API_TOKEN}}' },
      }],
    })

    const unavailable = reconcileReplayPreflightSecretStatus(local, [], false, true)

    expect(unavailable.valid).toBe(false)
    expect(unavailable.missing_secrets).toEqual([])
    expect(unavailable.checks?.find(check => check.id === 'secrets')?.detail).toBe('Project secret status is temporarily unavailable.')
  })

  it('makes extractor variables available only to later actions', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      actions: [
        {
          name: 'Create session',
          type: 'POST',
          method: 'POST',
          target: '/session/{{var.session_id}}',
          extractors: [
            { name: 'session_id', source: 'body', type: 'json_path', expression: '$.id' },
            { name: 'csrf_token', source: 'body', type: 'json_path', expression: '$.csrf' },
          ],
        },
        {
          name: 'Use token',
          type: 'GET',
          method: 'GET',
          target: '/session/{{var.session_id}}?csrf={{var.csrf_token}}',
        },
      ],
    })

    // HTTP replay sends the unresolved reference as placeholder text and warns.
    expect(preflight.valid).toBe(true)
    expect(preflight.missing_variables).toEqual(['session_id'])
    expect(preflight.checks?.find(check => check.id === 'variables')).toMatchObject({ status: 'warn', detail: 'Sent as placeholder text: session_id' })
    expect(preflight.warnings).toEqual(['variable(s) with no seed or preceding extractor are sent as placeholder text: session_id'])
  })

  it('counts a live-table step’s results as set for later steps', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      actions: [
        { name: 'Too early', type: 'GET', method: 'GET', target: '/jobs/{{var.job.values.id}}' },
        { name: 'Lease', type: 'live_table', target: '', params: { alias: 'jobs', operation: 'lease', result_prefix: 'job' } },
        { name: 'Use', type: 'GET', method: 'GET', target: '/jobs/{{var.job.values.id}}?v={{var.job.record_version}}&j={{var.jobless}}' },
      ],
    } as unknown as ScriptDefinition)
    // The use before the step stays flagged; a name that merely starts the same does not count.
    expect(preflight.missing_variables).toEqual(['job.values.id', 'jobless'])
  })

  it('blocks a missing variable that has no placeholder fallback', () => {
    const jsonHelper = buildLocalReplayPreflight({
      ...baseScript,
      actions: [{ name: 'Eval', type: 'source_json', target: '', params: { json_object: 'doc', buffer: '{{var.document}}' } }],
    })
    const browser = buildLocalReplayPreflight({
      ...baseScript,
      protocol: 'browser',
      actions: [{ name: 'Open', type: 'browser_navigate', target: '/stores/{{var.store}}' }],
    })
    expect(jsonHelper.valid).toBe(false)
    expect(jsonHelper.checks?.find(check => check.id === 'variables')).toMatchObject({ status: 'fail', detail: 'Unresolved: document' })
    expect(browser.valid).toBe(false)
    expect(browser.checks?.find(check => check.id === 'variables')?.status).toBe('fail')
  })

  it('flags empty and missing data source bindings', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      data_sources: [
        {
          name: 'users',
          type: 'csv',
          path: '',
          strategy: 'sequential',
          first_row_header: true,
        },
      ],
      parameters: [
        {
          name: 'account_id',
          type: 'file',
          data_source: 'accounts',
          column: 'id',
        },
      ],
    })

    expect(preflight.valid).toBe(false)
    expect(preflight.warnings).toEqual([
      'Data source users needs a file path or inline data.',
      'Parameter account_id references missing data source accounts.',
    ])
    expect(preflight.checks?.find(check => check.id === 'data_sources')?.status).toBe('fail')
  })

  it('ignores residual data_source fields on values-overridden and generator parameters', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      data_sources: [
        {
          name: 'merged_parameters',
          type: 'csv',
          inline_data: 'email\nalice@example.com\n',
          strategy: 'sequential',
          first_row_header: true,
        },
      ],
      parameters: [
        {
          name: 'active_user',
          type: 'file',
          data_source: 'merged_parameters',
          column: 'email',
        },
        {
          name: 'inline_override',
          type: 'file',
          data_source: 'deleted_before_merge',
          column: 'email',
          values: ['override@example.com'],
        },
        {
          name: 'generated_nonce',
          type: 'random_string',
          data_source: 'deleted_before_merge',
          column: 'nonce',
          length: 12,
        },
      ],
      actions: [
        {
          name: 'Login',
          type: 'GET',
          method: 'GET',
          target: '/login?u={{param.active_user}}&o={{param.inline_override}}&n={{param.generated_nonce}}',
        },
      ],
    })

    expect(preflight.valid).toBe(true)
    expect(preflight.data_source_issues).toEqual([])
    expect(preflight.warnings).toEqual([])
    expect(preflight.checks?.find(check => check.id === 'data_sources')).toMatchObject({
      status: 'warn',
      detail: '1 data source configured.',
    })
  })

  it('counts init, actions, and teardown in replay order', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      protocol: 'browser',
      config: {
        base_url: 'https://app.example.com',
        browser: {
          engine: 'webkit',
          capture_screenshots: 'on_failure',
        },
      },
      init: [
        { name: 'Init', type: 'GET', method: 'GET', target: '/init' },
      ],
      actions: [
        { name: 'Open', type: 'browser_navigate', target: '/' },
      ],
      teardown: [
        { name: 'Logout', type: 'GET', method: 'GET', target: '/logout' },
      ],
    } as ScriptDefinition & {
      init: ScriptActionDefinition[]
      teardown: ScriptActionDefinition[]
    })

    expect(preflight.action_count).toBe(3)
    expect(preflight.browser_required).toBe(true)
    expect(preflight.runtime_prerequisites).toEqual([
      'Browser engine: webkit',
      'Screenshot capture: on_failure',
    ])
    expect(preflight.checks?.find(check => check.id === 'runtime')?.status).toBe('warn')
    expect(preflight.checks?.find(check => check.id === 'evidence_capture')).toMatchObject({
      status: 'pass',
      detail: 'Replay will capture screenshot, DOM, console, and network evidence for browser review.',
    })
  })

  it('walks nested control-flow bodies for variables and replay action counts', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      protocol: 'browser',
      config: {
        base_url: 'https://app.example.com',
        browser: {
          engine: 'chromium',
        },
      },
      actions: [
        {
          name: 'Ready Branch',
          type: 'control_if',
          target: '',
          control: {
            condition: { left: '{{var.ready}}', op: 'eq', right: 'true' },
            steps: [
              {
                name: 'Create Cart',
                type: 'browser_click',
                target: '#create-cart',
                extractors: [
                  { name: 'cart_id', source: 'body', type: 'json_path', expression: '$.cart_id' },
                ],
              },
              {
                name: 'Add Items',
                type: 'control_loop',
                target: '',
                control: {
                  count: 3,
                  steps: [
                    { name: 'Add SKU', type: 'browser_click', target: '#sku-{{var.sku}}-{{var.cart_id}}' },
                  ],
                },
              },
            ],
            else: [
              { name: 'Guest Cart', type: 'browser_click', target: '#guest-cart' },
            ],
          },
        },
        {
          name: 'Checkout',
          type: 'browser_click',
          target: '#checkout-{{var.cart_id}}',
        },
      ],
    }, { ready: 'true' })

    expect(preflight.action_count).toBe(4)
    expect(preflight.expected_action_count).toBe(5)
    // As on the server: the loop body inside the then-branch sees cart_id, but
    // the else-branch never sets it, so Checkout may run without it.
    expect(preflight.missing_variables).toEqual(['cart_id', 'sku'])
    expect(preflight.late_produced_variables).toEqual(['cart_id'])
  })

	it('walks control_switch conditions, branches, review gates, and replay counts', () => {
		const preflight = buildLocalReplayPreflight({
			...baseScript,
			actions: [{
				name: 'Route', type: 'control_switch', target: '',
				control: {
					cases: [
						{ condition: { expr: 'var.route == "fast"' }, steps: [{ name: 'Fast', type: 'GET', target: '/fast/{{var.fast_id}}' }] },
						{ condition: { left: '{{var.route}}', op: 'eq', right: 'slow' }, steps: [{ name: 'Blocked', type: 'GET', target: '/slow', metadata: { execution_blocker: 'switch_gate' } }] },
					],
					default: [{ name: 'Fallback', type: 'GET', target: '/fallback' }],
				},
			}],
		}, { route: 'fast' })

		expect(preflight.valid).toBe(false)
		expect(preflight.issues).toEqual(expect.arrayContaining([expect.stringContaining('switch_gate')]))
		expect(preflight.action_count).toBe(3)
		expect(preflight.expected_action_count).toBe(1)
		expect(preflight.missing_variables).toEqual(['fast_id'])
	})

  it('treats http_sequence child extractors as available replay variables', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      actions: [
        {
          name: 'Create BAN',
          type: 'http_sequence',
          method: 'SEQUENCE',
          target: '/create',
          params: {
            requests: [
              {
                name: 'Submit',
                method: 'POST',
                target: '/create',
                extractors: [
                  { name: 'bannumber', source: 'body', type: 'regex', expression: 'BAN=(\\d+)' },
                  { name: 'error_message', source: 'body', type: 'regex', expression: 'Error=(.+)' },
                ],
              },
              {
                name: 'Confirm',
                method: 'POST',
                target: '/confirm',
                body: 'ban={{var.bannumber}}',
              },
            ],
          },
        },
        {
          name: 'Use BAN',
          type: 'POST',
          method: 'POST',
          target: '/ban',
          body: 'ban={{var.bannumber}}&message={{var.error_message}}',
        },
      ],
    })

    expect(preflight.missing_variables).toEqual([])
    expect(preflight.checks?.find(check => check.id === 'variables')?.status).toBe('pass')
  })

  it('walks http_sequence child extractors inside control-flow bodies', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      actions: [
        {
          name: 'Reserve Products',
          type: 'control_loop',
          target: '',
          control: {
            count: 1,
            steps: [
              {
                name: 'Get Available Sub List',
                type: 'http_sequence',
                method: 'SEQUENCE',
                target: '/available',
                params: {
                  requests: [
                    {
                      name: 'Submit',
                      method: 'POST',
                      target: '/available',
                      extractors: [
                        { name: 'subno', source: 'body', type: 'regex_ordinal', expression: 'SUB=(\\d+)' },
                      ],
                    },
                  ],
                },
              },
              {
                name: 'Set Product Number',
                type: 'http_sequence',
                method: 'SEQUENCE',
                target: '/set-product',
                params: {
                  requests: [
                    {
                      name: 'Submit',
                      method: 'POST',
                      target: '/set-product',
                      body: 'subNo={{var.subno}}',
                    },
                  ],
                },
              },
            ],
          },
        },
      ],
    })

    expect(preflight.missing_variables).toEqual([])
  })

  it('treats loop_index and foreach row bindings inside a loop body as available', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      data_sources: [
        { name: 'users', type: 'csv', path: '', inline_data: 'email\na@x.com', strategy: 'sequential', first_row_header: true },
      ],
      actions: [
        {
          name: 'Each User',
          type: 'control_loop',
          target: '',
          control: {
            for_each: { source: 'users', var: 'row' },
            steps: [
              { name: 'Greet', type: 'GET', method: 'GET', target: '/u/{{var.row.email}}/pass/{{var.loop_index}}' },
            ],
          },
        },
      ],
    })

    expect(preflight.missing_variables).toEqual([])
    expect(preflight.checks?.find(check => check.id === 'variables')?.status).toBe('pass')
  })

  it('allows loop_index in a control_loop while-condition', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      actions: [
        {
          name: 'While',
          type: 'control_loop',
          target: '',
          control: {
            condition: { left: '{{var.loop_index}}', op: 'lt', right: '3' },
            steps: [
              { name: 'Tick', type: 'GET', method: 'GET', target: '/tick' },
            ],
          },
        },
      ],
    })

    expect(preflight.missing_variables).toEqual([])
  })

  it('still flags loop_index referenced outside any loop body', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      actions: [
        { name: 'Stray', type: 'GET', method: 'GET', target: '/x/{{var.loop_index}}' },
      ],
    })

    expect(preflight.missing_variables).toEqual(['loop_index'])
  })

  it('still flags a foreach row binding used outside its loop body', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      data_sources: [
        { name: 'users', type: 'csv', path: '', inline_data: 'email\na@x.com', strategy: 'sequential', first_row_header: true },
      ],
      actions: [
        {
          name: 'Loop',
          type: 'control_loop',
          target: '',
          control: {
            for_each: { source: 'users', var: 'row' },
            steps: [
              { name: 'In', type: 'GET', method: 'GET', target: '/{{var.row.email}}' },
            ],
          },
        },
        { name: 'After', type: 'GET', method: 'GET', target: '/{{var.row.email}}' },
      ],
    })

    expect(preflight.missing_variables).toEqual(['row.email'])
  })

  it('warns when browser replay screenshot evidence is disabled', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      protocol: 'browser',
      config: {
        base_url: 'https://app.example.com',
        browser: {
          engine: 'chromium',
          capture_screenshots: 'off',
        },
      },
      actions: [
        { name: 'Open', type: 'browser_navigate', target: '/' },
      ],
    })

    expect(preflight.valid).toBe(true)
    expect(preflight.checks?.find(check => check.id === 'evidence_capture')).toMatchObject({
      status: 'warn',
      detail: 'Screenshot capture is disabled; enable per_action or on_error before using replay as promotion evidence.',
    })
  })
  it.each(['http', 'java_vuser', 'sap_gui'])('does not claim %s runtime availability from static checks', protocol => {
    const preflight = buildLocalReplayPreflight({ ...baseScript, protocol, actions: [] })
    expect(preflight.checks?.find(check => check.id === 'runtime')).toMatchObject({ status: 'warn' })
  })

  it('counts source-step outputs as producers, as the server does', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      actions: [
        { name: 'Offers', type: 'GET', method: 'GET', target: '/offers', extractors: [{ name: 'C_Body', source: 'body', type: 'regex', expression: '(.*)' }] },
        { name: 'Eval offers', type: 'source_json', target: '', params: { function: 'lr_eval_json', json_object: 'offers', buffer: '{{var.C_Body}}' } },
        { name: 'Offer ids', type: 'source_json', target: '', params: { function: 'lr_json_get_values', json_object: 'offers', value_param: 'C_OfferIds', query: '$.offers[*].id', select_all: 'Yes', save_all: true } },
        { name: 'Encode token', type: 'source_parameter', target: '', params: { function: 'web_convert_param', args: ['c_Token_URL', 'SourceString={{var.C_Body}}', 'TargetEncoding=URL'], save_param: 'c_Token_URL', source_string: '{{var.C_Body}}' } },
        {
          name: 'Copy',
          type: 'source_parameter',
          target: '',
          // The imported call is evidence: neither the snapshot nor the metadata is read.
          params: { function: 'lr_save_string', args: ['literal', 'Copy'], call_args: [{ name: 'source_snapshot', value: '{{var.evidence_only}}' }] },
          metadata: { source_snippet: '{{var.evidence_only}}' },
        },
        {
          name: 'Use',
          type: 'GET',
          method: 'GET',
          target: '/offers/{{var.c_offerids_3}}?n={{var.C_OfferIds_count}}&t={{var.c_token_url}}&c={{var.copy}}&all={{var.c_offerids}}',
        },
      ],
    })

    // A SelectAll value publishes slots and a count, not the plain name.
    expect(preflight.missing_variables).toEqual(['c_offerids'])
    expect(preflight.placeholder_variables).toEqual(['c_offerids'])
    expect(preflight.late_produced_variables).toEqual([])
  })

  it('blocks an undeclared parameter even where HTTP keeps variable placeholders', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      parameters: [{ name: 'Store', type: 'list', values: ['1'] }],
      actions: [{ name: 'Store', type: 'GET', method: 'GET', target: '/{{param.store}}/{{param.region}}/{{var.STORE}}' }],
    })
    expect(preflight.valid).toBe(false)
    expect(preflight.missing_variables).toEqual(['region'])
    expect(preflight.blocking_variables).toEqual(['region'])
    expect(preflight.param_blocking_variables).toEqual(['region'])
    expect(preflight.config_blocking_variables).toEqual([])
  })

  it('lists the blocking values a configuration reference blocks apart from producer order', () => {
    const preflight = buildLocalReplayPreflight({
      ...baseScript,
      config: { base_url: 'https://{{var.host}}' },
      actions: [
        { name: 'Early', type: 'GET', method: 'GET', target: 'https://bootstrap.example.com/{{var.host}}' },
        { name: 'Save host', type: 'source_parameter', target: '', params: { function: 'lr_save_string', args: ['api.example.com', 'host'] } },
        { name: 'Relative', type: 'GET', method: 'GET', target: '/profile' },
      ],
    })
    expect(preflight.blocking_variables).toEqual(['host'])
    expect(preflight.late_produced_variables).toEqual(['host'])
    expect(preflight.config_blocking_variables).toEqual(['host'])
    expect(preflight.param_blocking_variables).toEqual([])
  })

  it('matches the server preflight for each readiness parity draft', async () => {
    const cases = await readinessParityCases()
    expect(cases.length).toBeGreaterThan(0)
    const facts = (preflight: ReplayPreflight) => ({
      valid: preflight.valid,
      missing_variables: preflight.missing_variables || [],
      blocking_variables: preflight.blocking_variables || [],
      placeholder_variables: preflight.placeholder_variables || [],
      late_produced_variables: preflight.late_produced_variables || [],
      param_blocking_variables: preflight.param_blocking_variables || [],
      config_blocking_variables: preflight.config_blocking_variables || [],
      data_source_issues: preflight.data_source_issues || [],
      issues: preflight.issues || [],
    })
    // The server lists why a value blocks for a parameter and a configuration draft.
    expect(cases.flatMap(parity => parity.preflight.param_blocking_variables || [])).not.toEqual([])
    expect(cases.flatMap(parity => parity.preflight.config_blocking_variables || [])).not.toEqual([])
    for (const parity of cases) {
      expect({ name: parity.name, ...facts(buildLocalReplayPreflight(parity.script)) }).toEqual({ name: parity.name, ...facts(parity.preflight) })
    }
  })
})

describe('replayBlockingKinds', () => {
  const script: ScriptDefinition = {
    ...baseScript,
    config: { base_url: 'https://{{var.host}}' },
    actions: [{ name: 'Use', type: 'GET', method: 'GET', target: '/{{param.region}}' }],
  }

  it('trusts a current controller\'s lists, even when both are empty', () => {
    // The script would make region and host blocking kinds; the server's empty lists win.
    expect(replayBlockingKinds({ blocking_variables: ['host', 'region'], param_blocking_variables: [], config_blocking_variables: [] }, script))
      .toEqual({ param: new Set(), config: new Set() })
    expect(replayBlockingKinds({ blocking_variables: ['host', 'region'], config_blocking_variables: ['host'] }, script))
      .toEqual({ param: new Set(), config: new Set(['host']) })
  })

  it('derives the kinds from the script for an older stamp that omits or nulls the lists', () => {
    const derived = { param: new Set(['region']), config: new Set(['host']) }
    expect(replayBlockingKinds({ blocking_variables: ['host', 'region'] }, script)).toEqual(derived)
    const nulled = { blocking_variables: ['host', 'region'], param_blocking_variables: null, config_blocking_variables: null } as unknown as ReplayPreflight
    expect(replayBlockingKinds(nulled, script)).toEqual(derived)
    expect(replayBlockingKinds(nulled)).toEqual({ param: new Set(), config: new Set() })
  })

  it('matches the kinds every computed parity preflight sends', async () => {
    for (const parity of await readinessParityCases()) {
      expect(Array.isArray(parity.preflight.param_blocking_variables) && Array.isArray(parity.preflight.config_blocking_variables)).toBe(true)
      const local = buildLocalReplayPreflight(parity.script)
      expect(replayBlockingKinds(parity.preflight, parity.script)).toEqual(replayBlockingKinds(local))
    }
  })
})

describe('replayReviewGateIssues', () => {
  const browserScript: ScriptDefinition = {
    name: 'Browser gates',
    version: '1.0',
    protocol: 'browser',
    config: { base_url: 'https://app.example.com', browser: { review_policy: { allow_reviewed_javascript: false, allow_review_required: false } } },
    actions: [
      { name: 'Evaluate', type: 'browser_evaluate_js', target: 'document.title', metadata: { review_gate: 'javascript' } },
      { name: 'Review me', type: 'browser_click', target: '#go', metadata: { review_required: true } },
      { name: 'Legacy TLS', type: 'source_review', target: 'web_set_sockets_option', metadata: { execution_blocker: 'legacy_tls_replacement' } },
      { name: 'Bruno', type: 'browser_navigate', target: '/', metadata: { review_gate: 'bruno_missing_variables' } },
    ],
  }

  it('leaves out the browser review policy gates the server waives for a saved script, keeping the durable ones', () => {
    const all = replayReviewGateIssues(browserScript)
    expect(all).toEqual(expect.arrayContaining([
      'actions[0] "Evaluate": review-gated JavaScript requires config.browser.review_policy.allow_reviewed_javascript=true before replay',
      'actions[1] "Review me": review-required action requires config.browser.review_policy.allow_review_required=true before replay',
    ]))
    expect(replayReviewGateIssues(browserScript, { enforceBrowserPolicy: false })).toEqual([
      'actions[2] "Legacy TLS": execution blocker legacy_tls_replacement blocks replay until the imported behavior is resolved',
      'actions[3] "Bruno": review-required action blocks replay until review metadata is removed',
    ])
    // The preflight's own gates are the enforced set.
    expect(buildLocalReplayPreflight(browserScript).issues).toEqual(all)
  })
})

describe('withRefusedReviewGates', () => {
  const tls = (index: number) => `init[${index}] "web_set_sockets_option_${index}": execution blocker legacy_tls_replacement blocks replay until the imported behavior is resolved`
  const ready: ReplayPreflight = {
    valid: true, action_count: 1, expected_action_count: 1, data_source_count: 0, parameter_count: 0, issues: [],
    checks: [{ id: 'review_gates', label: 'Review gates', status: 'pass', detail: 'No review-gated actions block replay.' }],
  }

  it('adds the gates a refusal named, failing the review gates check', () => {
    const refused = withRefusedReviewGates(ready, [tls(0), tls(2)])
    expect(refused.valid).toBe(false)
    expect(refused.issues).toEqual([tls(0), tls(2)])
    expect(refused.checks).toEqual([{ id: 'review_gates', label: 'Review gates', status: 'fail', detail: `${tls(0)}; ${tls(2)}` }])
  })

  it('lists a gate the preflight already lists once', () => {
    const local: ReplayPreflight = { ...ready, valid: false, issues: [tls(0)], checks: [{ id: 'review_gates', label: 'Review gates', status: 'fail', detail: tls(0) }] }
    expect(withRefusedReviewGates(local, [tls(0)])).toBe(local)
    const merged = withRefusedReviewGates(local, [` ${tls(0)}`, tls(2)])
    expect(merged.issues).toEqual([tls(0), tls(2)])
    expect(merged.checks?.[0].detail).toBe(`${tls(0)}; ${tls(2)}`)
  })
})

describe('proxy credential secrets', () => {
  const proxied = (mode: string | undefined, extra: Partial<ScriptDefinition> = {}): ScriptDefinition => ({
    ...baseScript,
    config: {
      ...baseScript.config,
      http: { ...(mode === undefined ? {} : { proxy_mode: mode }), proxy: { url: 'http://proxy.example.test:8080', username: 'svc', password: '{{secret.ENTERPRISE_PROXY_PASSWORD}}' } },
    },
    ...extra,
  })

  it('does not require a secret only a not-in-use proxy credential references', () => {
    for (const mode of ['none', 'system', 'pac']) {
      const local = buildLocalReplayPreflight(proxied(mode))
      expect(local.required_secrets).toEqual([])
      expect(local.missing_secrets).toEqual([])
      expect(local.valid).toBe(true)
      const reconciled = reconcileReplayPreflightSecretStatus(local, [], true)
      expect(reconciled.valid).toBe(true)
      expect(reconciled.checks?.find(check => check.id === 'secrets')?.status).toBe('pass')
    }
  })

  it('requires a Custom proxy credential secret, worded as the proxy\'s until it is bound', () => {
    const script = proxied('custom')
    const local = buildLocalReplayPreflight(script)
    expect(local.required_secrets).toEqual(['ENTERPRISE_PROXY_PASSWORD'])
    const unbound = reconcileReplayPreflightSecretStatus(local, [{ name: 'ENTERPRISE_PROXY_PASSWORD', configured: false }], true, false, new Map(), script)
    expect(unbound.valid).toBe(false)
    expect(unbound.missing_secrets).toEqual(['ENTERPRISE_PROXY_PASSWORD'])
    expect(unbound.checks?.find(check => check.id === 'secrets')).toMatchObject({
      status: 'fail',
      detail: 'The proxy password uses the secret ENTERPRISE_PROXY_PASSWORD, which is not bound to a project secret. Bind a project secret to it, or change Proxy mode to No proxy, System or PAC.',
    })
    const bound = reconcileReplayPreflightSecretStatus(local, [{ name: 'ENTERPRISE_PROXY_PASSWORD', configured: true }], true, false, new Map(), script)
    expect(bound.valid).toBe(true)
    expect(bound.missing_secrets).toEqual([])
    // No mode and a proxy URL is Custom to the runtime.
    expect(buildLocalReplayPreflight(proxied(undefined)).required_secrets).toEqual(['ENTERPRISE_PROXY_PASSWORD'])
  })

  it('keeps a secret an inactive proxy credential shares with a step required, worded generically', () => {
    const script = proxied('system', { actions: [{ ...baseScript.actions[0], headers: { 'X-Proxy': '{{secret.ENTERPRISE_PROXY_PASSWORD}}' } }] })
    const local = buildLocalReplayPreflight(script)
    expect(local.required_secrets).toEqual(['ENTERPRISE_PROXY_PASSWORD'])
    const reconciled = reconcileReplayPreflightSecretStatus(local, [], true, false, new Map(), script)
    expect(reconciled.checks?.find(check => check.id === 'secrets')?.detail).toBe('Configure missing project secret: ENTERPRISE_PROXY_PASSWORD.')
  })

  it('names an inactive proxy-only secret after the required wording when a step needs another secret', () => {
    const script = proxied('system', { actions: [{ ...baseScript.actions[0], headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }] })
    const inactive = 'Not needed for the current Proxy mode: ENTERPRISE_PROXY_PASSWORD'
    const local = buildLocalReplayPreflight(script)
    expect(local.required_secrets).toEqual(['LOGIN_TOKEN'])
    expect(local.checks?.find(check => check.id === 'secrets')?.detail).toBe(`LOGIN_TOKEN; ${inactive}`)
    const configured = reconcileReplayPreflightSecretStatus(local, [{ name: 'LOGIN_TOKEN', configured: true }], true, false, new Map(), script)
    expect(configured.valid).toBe(true)
    expect(configured.checks?.find(check => check.id === 'secrets')).toMatchObject({ status: 'pass', detail: `1 project secret configured; ${inactive}` })
    const missing = reconcileReplayPreflightSecretStatus(local, [], true, false, new Map(), script)
    expect(missing.valid).toBe(false)
    expect(missing.missing_secrets).toEqual(['LOGIN_TOKEN'])
    expect(missing.checks?.find(check => check.id === 'secrets')).toMatchObject({ status: 'fail', detail: `Configure missing project secret: LOGIN_TOKEN; ${inactive}` })
    // A script with no inactive proxy secret keeps the plain wording.
    const plain = { ...script, config: baseScript.config }
    expect(reconcileReplayPreflightSecretStatus(buildLocalReplayPreflight(plain), [{ name: 'LOGIN_TOKEN', configured: true }], true, false, new Map(), plain)
      .checks?.find(check => check.id === 'secrets')?.detail).toBe('1 project secret configured.')
  })

  it('drops an inactive proxy-only secret an older controller\'s preflight still requires', () => {
    const script = proxied('pac')
    const older: ReplayPreflight = { ...buildLocalReplayPreflight(script), required_secrets: ['ENTERPRISE_PROXY_PASSWORD'], missing_secrets: ['ENTERPRISE_PROXY_PASSWORD'] }
    const reconciled = reconcileReplayPreflightSecretStatus(older, [], true, false, new Map(), script)
    expect(reconciled.required_secrets).toEqual([])
    expect(reconciled.missing_secrets).toEqual([])
    expect(reconciled.valid).toBe(true)
    // Without the script the list is the controller's.
    expect(reconcileReplayPreflightSecretStatus(older, [], true).missing_secrets).toEqual(['ENTERPRISE_PROXY_PASSWORD'])
  })

  it('applies the same rule to the browser proxy', () => {
    const browser = (server?: string): ScriptDefinition => ({
      ...baseScript,
      protocol: 'browser',
      config: { ...baseScript.config, browser: { proxy: { ...(server ? { server } : {}), username: 'svc', password: '{{secret.BROWSER_PROXY_PASSWORD}}' } } },
    })
    expect(buildLocalReplayPreflight(browser()).required_secrets).toEqual([])
    const script = browser('http://proxy.example.test:3128')
    const local = buildLocalReplayPreflight(script)
    expect(local.required_secrets).toEqual(['BROWSER_PROXY_PASSWORD'])
    expect(reconcileReplayPreflightSecretStatus(local, [], true, false, new Map(), script).checks?.find(check => check.id === 'secrets')?.detail)
      .toBe('The browser proxy password uses the secret BROWSER_PROXY_PASSWORD, which is not bound to a project secret. Bind a project secret to it, or clear the browser proxy server.')
  })

  it('never gates replay on an encrypted proxy password an older import stamped on a step', () => {
    const script: ScriptDefinition = {
      ...proxied('custom'),
      init: [{ name: 'Proxy settings', type: 'source_review', target: '', metadata: { execution_blocker: 'encrypted_proxy_password' } }],
    } as ScriptDefinition
    expect(replayReviewGateIssues(script)).toEqual([])
    const both = { ...script, init: [{ name: 'Proxy settings', type: 'source_review', target: '', metadata: { execution_blockers: ['encrypted_proxy_password', 'legacy_tls_replacement'] } }] } as ScriptDefinition
    expect(replayReviewGateIssues(both)).toEqual(['init[0] "Proxy settings": execution blocker legacy_tls_replacement blocks replay until the imported behavior is resolved'])
  })
})

describe('actionTemplateVariableNames', () => {
  it('collects non-secret template references structurally and caches by action identity', () => {
    const action = {
      name: 'Submit',
      type: 'POST',
      target: '/orders/{{var.order_id}}',
      headers: { 'X-{{param.header_key}}': '{{data.pool.col}}' },
      body: '{"secret":"{{secret.API_KEY:token}}","env":"{{env.STAGE}}"}',
    } as unknown as ScriptActionDefinition
    const first = actionTemplateVariableNames(action)
    expect([...first]).toEqual(['order_id', 'header_key', 'pool.col', 'STAGE'])
    expect(actionTemplateVariableNames(action)).toBe(first)
  })
})

describe('buildLocalReplayPreflight secret cache equivalence', () => {
  it('collects secrets across repeated calls, review-only exclusions, control nested steps, and single-action edits', () => {
    const unchangedStep: ScriptActionDefinition = {
      name: 'Query DB',
      type: 'db_query',
      target: 'select 1',
      params: { dsn_secret: 'DB_PRIMARY' },
      headers: { Authorization: 'Bearer {{secret.API_TOKEN:bearer}}' },
    }
    const ignoredReview: ScriptActionDefinition = {
      name: 'Ignored review evidence',
      type: 'source_review',
      target: '{{secret.SHOULD_BE_IGNORED}}',
      params: { connection_string_secret: 'IGNORED_CONN' },
    }
    const controlBlock: ScriptActionDefinition = {
      name: 'Loop block',
      type: 'control_loop',
      target: '',
      control: {
        count: 1,
        condition: { expr: '{{secret.LOOP_COND}}' },
        steps: [
          {
            name: 'Inside loop',
            type: 'POST',
            target: '/submit',
            body: '{{secret.INNER_SECRET}}',
          },
        ],
      },
    }
    const editableStep: ScriptActionDefinition = {
      name: 'Mutable target',
      type: 'GET',
      target: '/items',
      headers: { 'X-Key': '{{secret.INITIAL_KEY}}' },
    }

    const firstScript: ScriptDefinition = {
      ...baseScript,
      actions: [unchangedStep, ignoredReview, controlBlock, editableStep],
    }
    const firstPreflight = buildLocalReplayPreflight(firstScript)
    expect(firstPreflight.required_secrets).toEqual([
      'API_TOKEN:bearer',
      'DB_PRIMARY',
      'INITIAL_KEY',
      'INNER_SECRET',
      'LOOP_COND',
    ])
    // Second run on same action references hits WeakMap caches and matches byte-for-byte.
    expect(buildLocalReplayPreflight(firstScript)).toEqual(firstPreflight)

    // Immutably replacing only one action preserves cached results for sibling/control steps.
    const editedScript: ScriptDefinition = {
      ...firstScript,
      actions: [
        unchangedStep,
        ignoredReview,
        controlBlock,
        { ...editableStep, headers: { 'X-Key': '{{secret.UPDATED_KEY}}' } },
      ],
    }
    expect(buildLocalReplayPreflight(editedScript).required_secrets).toEqual([
      'API_TOKEN:bearer',
      'DB_PRIMARY',
      'INNER_SECRET',
      'LOOP_COND',
      'UPDATED_KEY',
    ])
  })
})
