import { describe, expect, it } from 'vitest'

import { type AuthoringComponent } from '../types'
import { composeComponentDraft, createApiDraft, createDatabaseDraft, createGrpcDraft, createIbmMqDraft, createJavaHttpDraft, createJmsDraft, createKafkaDraft, createNetworkDraft, createServiceBusJmsDraft, createSoapDraft, createWebDraft, createWebSocketDraft } from './scriptDraftFactories'
import { transitionScriptProtocol } from './scriptEditorRuntimeSettingsModel'
import { createScriptEditorState } from './scriptEditorState'
import { EMPTY_SCRIPT } from './scriptEditorUtils'

describe('scriptDraftFactories', () => {
  it.each([
    ['the empty editor', () => createScriptEditorState().documentHistory.script], ['API', createApiDraft], ['browser', createWebDraft], ['SOAP', createSoapDraft],
    ['Java HTTP', createJavaHttpDraft], ['JMS', createJmsDraft], ['WebSocket', createWebSocketDraft], ['gRPC', createGrpcDraft],
    ['database', createDatabaseDraft], ['network', createNetworkDraft],
  ])('turns per-step transactions on when a new draft (%s) becomes an Appium script', (_name, create) => {
    expect(create().config.run_logic?.auto_transactions).toBeUndefined()
    expect(transitionScriptProtocol(create(), 'appium').script.config.run_logic?.auto_transactions).toBe('per_action')
  })

  it('creates the default API script draft', () => {
    expect(createApiDraft()).toEqual(expect.objectContaining({
      name: '',
      version: '1.0.0',
      protocol: 'http',
      actions: [],
      config: expect.objectContaining({
        base_url: '',
        think_time: { type: 'fixed', mean_ms: 1000 },
        pacing: { type: 'none' },
      }),
    }))
  })

  it('creates the default browser script draft', () => {
    expect(createWebDraft()).toEqual(expect.objectContaining({
      protocol: 'browser',
      config: expect.objectContaining({
        browser: expect.objectContaining({
          engine: 'chromium',
          headless: true,
          client_metrics: true,
          capture_screenshots: 'per_action',
          download_resources: 'recorded',
          viewport: { width: 1440, height: 900 },
        }),
      }),
    }))
  })

  it('creates the default JMS script draft', () => {
    expect(createJmsDraft()).toEqual(expect.objectContaining({
      protocol: 'jms-solace',
      config: expect.objectContaining({
        jms: expect.objectContaining({
          provider: 'solace',
          destination_type: 'queue',
          acknowledgement: 'auto',
          delivery_mode: 'persistent',
          timeout_ms: 5000,
          mock: true,
        }),
      }),
    }))
  })

  it('creates the IBM MQ script draft', () => {
    const draft = createIbmMqDraft()
    expect(draft.protocol).toBe('jms-ibmmq')
    expect(draft.config?.jms?.provider).toBe('ibmmq')
    expect(draft.actions.length).toBe(0)
  })

  it('creates the Azure Service Bus JMS script draft', () => {
    const draft = createServiceBusJmsDraft()
    expect(draft.protocol).toBe('jms-servicebus')
    expect(draft.config?.jms).toEqual(expect.objectContaining({
      provider: 'servicebus',
      destination_type: 'queue',
      subscription: '',
      mock: true,
    }))
  })

  it('creates first-class native protocol drafts', () => {
    expect(createWebSocketDraft()).toEqual(expect.objectContaining({
      protocol: 'websocket',
      config: expect.objectContaining({
        websocket: expect.objectContaining({ reconnect: true, read_timeout_ms: 30000 }),
      }),
      actions: [expect.objectContaining({ type: 'ws_connect' })],
    }))
    expect(createGrpcDraft()).toEqual(expect.objectContaining({
      protocol: 'grpc',
      config: expect.objectContaining({
        grpc: expect.objectContaining({ use_reflection: true, timeout_ms: 30000 }),
      }),
      actions: [expect.objectContaining({ type: 'grpc_unary', target: 'package.Service/Method' })],
    }))
    expect(createDatabaseDraft()).toEqual(expect.objectContaining({
      protocol: 'database',
      config: expect.objectContaining({
        database: expect.objectContaining({ driver: 'sqlite', read_only: true }),
      }),
      actions: [expect.objectContaining({ type: 'db_query', target: 'select 1 as ok' })],
    }))
    expect(createNetworkDraft()).toEqual(expect.objectContaining({
      protocol: 'network',
      config: expect.objectContaining({
        network: expect.objectContaining({ subprotocol: 'tcp', host: 'localhost' }),
      }),
      actions: [expect.objectContaining({ type: 'network_health' })],
    }))
  })

  it('creates the default SOAP script draft', () => {
    expect(createSoapDraft()).toEqual(expect.objectContaining({
      protocol: 'soap',
      config: expect.objectContaining({
        soap: expect.objectContaining({
          version: '1.1',
          namespaces: expect.objectContaining({
            soapenv: 'http://schemas.xmlsoap.org/soap/envelope/',
          }),
          fault_handling: expect.objectContaining({
            fail_on_fault: true,
          }),
        }),
      }),
      actions: [expect.objectContaining({
        type: 'POST',
        method: 'POST',
        soap: expect.objectContaining({
          body_mode: 'raw_xml',
        }),
      })],
    }))
  })

  it('creates the Java-over-HTTP draft on top of the HTTP protocol surface', () => {
    expect(createJavaHttpDraft()).toEqual(expect.objectContaining({
      protocol: 'java_http',
      actions: [expect.objectContaining({
        method: 'POST',
      })],
      config: expect.objectContaining({
        base_url: '',
        java_http: expect.objectContaining({
          codec: 'java_serialized_object_base64',
          helper_mode: 'embedded',
          body_encoding: 'base64',
        }),
      }),
    }))
  })

  it('never seeds a Java-over-HTTP setting the embedded runner rejects', () => {
    const javaHTTP = createJavaHttpDraft().config.java_http || {}
    for (const rejected of ['extractor_type', 'object_schema', 'request_mapping']) {
      expect(javaHTTP).not.toHaveProperty(rejected)
    }
  })

  describe('composeComponentDraft', () => {
    it('seeds an HTTP draft from a request-group component and carries name, actions, data sources, and parameters', () => {
      const component: AuthoringComponent = {
        id: 'http-core-api-request-group',
        kind: 'request_group',
        name: 'Core API Request Group',
        protocols: ['http', 'devweb', 'har', 'jmeter'],
        summary: 'Reusable transaction group.',
        actions: [
          { name: 'Health Check', type: 'request', method: 'GET', target: '/health' },
          { name: 'Lookup Entity', type: 'request', method: 'GET', target: '/api/entities/1' },
        ],
        data_sources: [{ name: 'users', type: 'csv', path: 'users.csv', strategy: 'unique', first_row_header: true }],
        parameters: [{ name: 'username', type: 'file', data_source: 'users', column: 'username' }],
      }

      const draft = composeComponentDraft(component)

      expect(draft.protocol).toBe('http')
      expect(draft.name).toBe('Core API Request Group')
      expect(draft.actions.map(action => action.name)).toEqual(['Health Check', 'Lookup Entity'])
      expect(draft.data_sources).toEqual(component.data_sources)
      expect(draft.parameters).toEqual(component.parameters)
    })

    it('preserves init, actions, and teardown as distinct execution phases', () => {
      const component: AuthoringComponent = {
        id: 'mixed',
        kind: 'request_group',
        name: 'Mixed Phases',
        protocols: ['http'],
        summary: 'Has every phase.',
        init: [{ name: 'Acquire Token', type: 'request', method: 'POST', target: '/oauth/token' }],
        actions: [{ name: 'Main Call', type: 'request', method: 'GET', target: '/api' }],
        teardown: [{ name: 'Logout', type: 'request', method: 'POST', target: '/logout' }],
      }

      const draft = composeComponentDraft(component)

      expect(draft.init?.map(action => action.name)).toEqual(['Acquire Token'])
      expect(draft.actions.map(action => action.name)).toEqual(['Main Call'])
      expect(draft.teardown?.map(action => action.name)).toEqual(['Logout'])
    })

    it('merges component config onto the base draft config', () => {
      const component: AuthoringComponent = {
        id: 'http-oauth-bearer-auth-flow',
        kind: 'auth_flow',
        name: 'OAuth Bearer Token Flow',
        protocols: ['http', 'soap'],
        summary: 'Token acquisition.',
        config: { http: { default_headers: { Authorization: 'Bearer {{var.access_token}}' } } },
        init: [{ name: 'Acquire Access Token', type: 'request', method: 'POST', target: '/oauth/token' }],
      }

      const draft = composeComponentDraft(component)

      expect(draft.config).toEqual(expect.objectContaining({
        base_url: '',
        http: { default_headers: { Authorization: 'Bearer {{var.access_token}}' } },
      }))
    })

    it('selects the browser base draft for browser-family components', () => {
      const component: AuthoringComponent = {
        id: 'browser-login-transaction',
        kind: 'login_transaction',
        name: 'Browser Login Transaction',
        protocols: ['browser', 'trueclient2_web'],
        summary: 'Login sequence.',
        actions: [{ name: 'Open Login', type: 'browser_navigate', target: '/login' }],
      }

      const draft = composeComponentDraft(component)

      expect(draft.protocol).toBe('browser')
      expect(draft.config).toHaveProperty('browser')
    })

    it('selects the SOAP base draft when soap is the leading protocol', () => {
      const component: AuthoringComponent = {
        id: 'soap-only',
        kind: 'request_group',
        name: 'SOAP Group',
        protocols: ['soap'],
        summary: 'SOAP flow.',
        actions: [{ name: 'Call', type: 'POST', target: '/svc' }],
      }

      expect(composeComponentDraft(component).protocol).toBe('soap')
    })

    it('selects the IBM MQ base draft when jms-ibmmq is the leading protocol', () => {
      const jmsComp: AuthoringComponent = {
        id: 'ibmmq-only',
        kind: 'request_group',
        name: 'IBM MQ Group',
        protocols: ['jms-ibmmq'],
        summary: 'MQ flow.',
        actions: [{ name: 'Put', type: 'jms_put', target: 'queue' }],
      }
      expect(composeComponentDraft(jmsComp).protocol).toBe('jms-ibmmq')
    })

    it('selects native protocol base drafts for native components', () => {
      const component: AuthoringComponent = {
        id: 'database-query',
        kind: 'request_group',
        name: 'Database Query',
        protocols: ['database'],
        summary: 'SQL query flow.',
        actions: [{ name: 'Lookup', type: 'db_query', target: 'select 1' }],
      }

      const draft = composeComponentDraft(component)

      expect(draft.protocol).toBe('database')
      expect(draft.config).toHaveProperty('database')
    })

    it('falls back to the HTTP draft for all-protocol (*) components and omits empty data sources', () => {
      const component: AuthoringComponent = {
        id: 'shared-user-data-pool',
        kind: 'data_pool',
        name: 'Shared User Data Pool',
        protocols: ['*'],
        summary: 'CSV-backed data.',
        data_sources: [{ name: 'users', type: 'csv', path: 'users.csv', strategy: 'unique', first_row_header: true }],
      }

      const draft = composeComponentDraft(component)

      expect(draft.protocol).toBe('http')
      expect(draft.actions).toEqual([])
      expect(draft.data_sources).toEqual(component.data_sources)
    })
  })

  it('leaves continue_on_error unset in every new draft so the default (on) applies', () => {
    const drafts = {
      api: createApiDraft(), soap: createSoapDraft(), javaHttp: createJavaHttpDraft(), web: createWebDraft(),
      jms: createJmsDraft(), ibmMq: createIbmMqDraft(), serviceBus: createServiceBusJmsDraft(), kafka: createKafkaDraft(),
      webSocket: createWebSocketDraft(), grpc: createGrpcDraft(), database: createDatabaseDraft(), network: createNetworkDraft(),
      empty: EMPTY_SCRIPT,
    }
    for (const [name, draft] of Object.entries(drafts)) {
      expect(draft.config.error_handling?.continue_on_error, name).toBeUndefined()
    }
  })
})
