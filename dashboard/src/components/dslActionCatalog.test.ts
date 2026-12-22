import { afterEach, describe, expect, it } from 'vitest'

import {
  dslActionNeedsExplicitTarget,
  dslActionTargetInfo,
  dslActionTypesForProtocol,
  dslActionUsesSelector,
  dslActionUsesValue,
  dslLegacyProtocolAdvisory,
  dslProtocolFamily,
  dslSpecForActionType,
  setCachedDslActionCatalog,
  type DslActionCatalog,
} from './dslActionCatalog'

const testCatalog: DslActionCatalog = {
  protocols: ['browser', 'database', 'http', 'jms', 'kafka', 'websocket'],
  common_fields: [
    { name: 'name', required: true, kind: 'string' },
    { name: 'type', required: true, kind: 'string' },
  ],
  actions: [
    {
      type: 'browser_click',
      protocols: ['browser'],
      summary: 'Clicks an element.',
      fields: [
        { name: 'target', kind: 'string' },
        { name: 'selector', kind: 'string' },
        { name: 'sync', kind: 'object' },
      ],
      require_one_of: [['target', 'selector']],
    },
    {
      type: 'browser_press_key',
      protocols: ['browser'],
      summary: 'Presses a key.',
      fields: [
        { name: 'selector', kind: 'string' },
        { name: 'value', kind: 'string' },
        { name: 'params.key', kind: 'string' },
      ],
      require_one_of: [['value', 'params.key', 'params.key_name']],
    },
    {
      type: 'db_query',
      aliases: ['database_query', 'query', 'select'],
      protocols: ['database'],
      summary: 'Runs a SQL query.',
      fields: [
        { name: 'target', kind: 'string' },
        { name: 'body', kind: 'string' },
      ],
      require_one_of: [['target', 'body']],
    },
    {
      type: 'ws_connect',
      protocols: ['websocket'],
      summary: 'Opens the connection.',
      fields: [{ name: 'target', required: true, kind: 'string' }],
    },
    {
      type: 'jms_publish',
      protocols: ['jms'],
      summary: 'Publishes a message.',
      fields: [{ name: 'target', kind: 'string' }],
    },
    {
      type: 'source_transaction',
      protocols: ['*'],
      summary: 'Imported transaction marker.',
      fields: [{ name: 'params.function', kind: 'string' }],
    },
  ],
}

afterEach(() => setCachedDslActionCatalog(null))

describe('dslProtocolFamily', () => {
  it.each(['http/1.1', 'http/2', ' http/2 '])('resolves %s to the HTTP action family', protocol => {
    expect(dslProtocolFamily(protocol)).toBe('http')
  })

  it('collapses jms provider protocols onto the jms family', () => {
    expect(dslProtocolFamily('jms-solace')).toBe('jms')
    expect(dslProtocolFamily('jms-servicebus')).toBe('jms')
    expect(dslProtocolFamily('jms-ibmmq')).toBe('jms')
    expect(dslProtocolFamily('http')).toBe('http')
  })
})

describe('dslSpecForActionType', () => {
  it('resolves canonical types, aliases, and legacy loadrunner_* spellings', () => {
    setCachedDslActionCatalog(testCatalog)
    expect(dslSpecForActionType('browser_click')?.type).toBe('browser_click')
    expect(dslSpecForActionType('select')?.type).toBe('db_query')
    expect(dslSpecForActionType('loadrunner_transaction')?.type).toBe('source_transaction')
    expect(dslSpecForActionType('nope')).toBeNull()
  })
})

describe('dslActionTypesForProtocol', () => {
  it('filters to the protocol family and includes engine actions where valid', () => {
    setCachedDslActionCatalog(testCatalog)
    const browserTypes = dslActionTypesForProtocol('browser').map(spec => spec.type)
    expect(browserTypes).toContain('browser_click')
    expect(browserTypes).toContain('source_transaction')
    expect(browserTypes).not.toContain('db_query')

    const jmsTypes = dslActionTypesForProtocol('jms-solace').map(spec => spec.type)
    expect(jmsTypes).toContain('jms_publish')
    expect(jmsTypes).toContain('source_transaction')

    const kafkaTypes = dslActionTypesForProtocol('kafka').map(spec => spec.type)
    expect(kafkaTypes).toContain('source_transaction')
  })

  it.each(['http/1.1', 'http/2'])('offers the same catalog actions for %s as canonical HTTP', protocol => {
    setCachedDslActionCatalog({ ...testCatalog, actions: [...testCatalog.actions, { type: 'GET', protocols: ['http'], summary: 'HTTP read.', fields: [] }] })
    expect(dslActionTypesForProtocol(protocol).map(spec => spec.type)).toEqual(dslActionTypesForProtocol('http').map(spec => spec.type))
    expect(dslActionTypesForProtocol(protocol).map(spec => spec.type)).toContain('GET')
  })

  it('returns empty without a catalog', () => {
    expect(dslActionTypesForProtocol('browser')).toEqual([])
  })
})

describe('dslActionUsesSelector / dslActionUsesValue', () => {
  it('derives input visibility from catalog fields', () => {
    setCachedDslActionCatalog(testCatalog)
    expect(dslActionUsesSelector('browser_click')).toBe(true)
    expect(dslActionUsesValue('browser_click')).toBe(false)
    expect(dslActionUsesValue('browser_press_key')).toBe(true)
  })

  it('falls back to the legacy lists when the catalog is missing', () => {
    expect(dslActionUsesSelector('browser_click')).toBe(true)
    expect(dslActionUsesSelector('browser_navigate')).toBe(false)
    expect(dslActionUsesValue('browser_fill')).toBe(true)
    expect(dslActionUsesValue('browser_click')).toBe(false)
  })
})

describe('dslActionNeedsExplicitTarget', () => {
  const fallback = (actionType: string) => actionType.startsWith('browser_')

  it('uses required target and one-of groups from the catalog', () => {
    setCachedDslActionCatalog(testCatalog)
    expect(dslActionNeedsExplicitTarget('ws_connect', fallback)).toBe(true)
    expect(dslActionNeedsExplicitTarget('browser_click', fallback)).toBe(true)
    // press_key has no target requirement — the legacy heuristic false-flagged it.
    expect(dslActionNeedsExplicitTarget('browser_press_key', fallback)).toBe(false)
    // jms_publish target falls back to config.jms.destination.
    expect(dslActionNeedsExplicitTarget('jms_publish', fallback)).toBe(false)
    expect(dslActionNeedsExplicitTarget('source_transaction', fallback)).toBe(false)
  })

  it('delegates to the fallback when the catalog is missing or lacks the type', () => {
    expect(dslActionNeedsExplicitTarget('browser_press_key', fallback)).toBe(true)
    setCachedDslActionCatalog(testCatalog)
    expect(dslActionNeedsExplicitTarget('mystery_type', fallback)).toBe(false)
  })
})

describe('effective_protocols, legacy HTTP spellings, and dslActionTargetInfo', () => {
  it('filters engine actions by effective_protocols when present', () => {
    setCachedDslActionCatalog({
      ...testCatalog,
      actions: [
        ...testCatalog.actions,
        { type: 'GET', protocols: ['http'], summary: 'HTTP GET.', fields: [{ name: 'target', required: true, kind: 'string' }] },
        { type: 'http_async_start', protocols: ['*'], effective_protocols: ['http'], summary: 'Start async.', fields: [] },
        { type: 'source_verification', protocols: ['*'], effective_protocols: ['http', 'soap'], summary: 'Check.', fields: [] },
        { type: 'cookie_clear', protocols: ['*'], effective_protocols: ['http', 'soap', 'java_http'], summary: 'Clear cookies.', fields: [] },
      ],
    })
    expect(dslActionTypesForProtocol('http').map(s => s.type)).toEqual(expect.arrayContaining(['http_async_start', 'source_verification', 'cookie_clear', 'GET']))
    expect(dslActionTypesForProtocol('https').map(s => s.type)).toEqual(expect.arrayContaining(['http_async_start', 'source_verification', 'cookie_clear', 'GET']))
    // dslProtocolFamily remains unchanged (mirrors Go ProtocolFamily).
    expect(dslProtocolFamily('https')).toBe('https')
    expect(dslLegacyProtocolAdvisory('https')).toContain('change the protocol to http')
    expect(dslLegacyProtocolAdvisory('web_http')).toContain('not a runnable protocol')
    expect(dslLegacyProtocolAdvisory('http')).toBeNull()
    const kafkaTypes = dslActionTypesForProtocol('kafka').map(s => s.type)
    expect(kafkaTypes).toContain('source_transaction')
    expect(kafkaTypes).not.toContain('http_async_start')
    expect(kafkaTypes).not.toContain('source_verification')
    expect(kafkaTypes).not.toContain('cookie_clear')
  })

  it('distinguishes strictly required target from one-of target alternatives and no-target actions', () => {
    expect(dslActionTargetInfo(testCatalog.actions.find(a => a.type === 'ws_connect'))).toEqual({ accepts: true, required: true, alternatives: [] })
    expect(dslActionTargetInfo(testCatalog.actions.find(a => a.type === 'db_query'))).toEqual({ accepts: true, required: false, alternatives: ['body'] })
    expect(dslActionTargetInfo(testCatalog.actions.find(a => a.type === 'jms_publish'))).toEqual({ accepts: true, required: false, alternatives: [] })
    expect(dslActionTargetInfo(testCatalog.actions.find(a => a.type === 'source_transaction'))).toEqual({ accepts: false, required: false, alternatives: [] })
    expect(dslActionTargetInfo(null)).toEqual({ accepts: true, required: false, alternatives: [] })
  })
})
