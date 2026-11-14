// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import MapOverrideEditor from './MapOverrideEditor'
import { type ProtocolOverrideFieldSpec } from '../runtime-settings/protocolOverrideFieldSpecs'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

function render(spec: ProtocolOverrideFieldSpec, effective: Record<string, unknown>) {
  act(() => {
    root.render(
      <MapOverrideEditor
        spec={spec}
        effective={effective}
        inherited={{}}
        overridden={() => true}
        setPath={() => {}}
        resetPath={() => {}}
      />,
    )
  })
}

const warnings = () => Array.from(container.querySelectorAll('[data-testid="map-override-case-variant-warning"]')).map(node => node.textContent)

describe('MapOverrideEditor case-variant keys', () => {
  it('says case-variant keys of a case-sensitive map stay separate', () => {
    render({ path: 'jms.properties', label: 'JMS connection properties', kind: 'map', group: 'JMS', credentialKeys: 'setting' }, { clientID: 'a', ClientID: 'b', other: 'c' })
    expect(warnings()).toEqual(['clientID, ClientID differ only in letter case. They are kept as separate keys.'])
  })

  it('warns that case-variant gRPC metadata names are one name a plan refuses', () => {
    render({ path: 'grpc.metadata', label: 'Default gRPC metadata', kind: 'map', group: 'gRPC', credentialKeys: 'header' }, { 'x-tenant': 'a', 'X-Tenant': 'b' })
    expect(warnings()).toEqual(['x-tenant, X-Tenant are one name in any letter case, so an execution plan refuses them. Keep one.'])
  })

  it('names each group of case-variant keys once', () => {
    render({ path: 'jms.properties', label: 'JMS connection properties', kind: 'map', group: 'JMS', credentialKeys: 'setting' }, { Region: '1', zone: '2', REGION: '3', Zone: '4' })
    expect(warnings()).toEqual([
      'Region, REGION differ only in letter case. They are kept as separate keys.',
      'zone, Zone differ only in letter case. They are kept as separate keys.',
    ])
  })

  it('shows no warning for distinct keys', () => {
    render({ path: 'jms.properties', label: 'JMS connection properties', kind: 'map', group: 'JMS', credentialKeys: 'setting' }, { a: '1', b: '2' })
    expect(warnings()).toEqual([])
  })
})
