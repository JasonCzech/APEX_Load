import { describe, expect, it } from 'vitest'

import { emptyActionForProtocol } from './scriptActionTemplates'
import source from './scriptActionTemplates.ts?raw'
import { createKafkaDraft } from './scriptDraftFactories'

describe('scriptActionTemplates', () => {
  it('stays free of runtime imports to preserve route bundle isolation', () => {
    const runtimeImports = source
      .split('\n')
      .filter((line: string) => line.startsWith('import ') && !line.startsWith('import type '))
    expect(runtimeImports).toEqual([])
  })

  it('seeds a valid protocol action for every catalog protocol family', () => {
    const expected: Record<string, string> = {
      http: 'GET',
      'http/1.1': 'GET',
      'http/2': 'GET',
      soap: 'POST',
      java_http: 'POST',
      browser: 'browser_navigate',
      jms: 'jms_publish',
      'jms-solace': 'jms_publish',
      'jms-ibmmq': 'jms_publish',
      'jms-servicebus': 'jms_publish',
      websocket: 'ws_connect',
      grpc: 'grpc_unary',
      database: 'db_query',
      network: 'network_health',
      appium: 'appium_tap',
      kafka: 'kafka_produce',
      eventhubs: 'eventhubs_produce',
      java_vuser: 'java_vuser_run',
      sap_gui: 'sapgui_connect',
    }
    for (const [protocol, expectedType] of Object.entries(expected)) {
      const action = emptyActionForProtocol(protocol, 'Step_1')
      expect(action.type, protocol).toBe(expectedType)
      expect(action.name, protocol).toBe('Step_1')
    }
  })

  it('matches the Kafka draft first-action shape and clones cleanly', () => {
    const fromTemplate = emptyActionForProtocol('kafka', 'Produce_Event')
    const fromDraft = createKafkaDraft().actions[0]
    expect(fromTemplate).toEqual(fromDraft)
    fromTemplate.assertions!.push({ type: 'status_code', expected: 200 })
    expect(emptyActionForProtocol('kafka').assertions).toEqual([{ type: 'offset_advanced' }])
  })
})
