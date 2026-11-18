import { describe, expect, it } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import { readConfigValueAtPath, withScriptFieldValue } from './scriptFieldPath'

const script: ScriptDefinition = {
  name: 'Checkout',
  version: '1.0.0',
  protocol: 'http',
  config: {
    base_url: 'https://shop.example.test',
    http: { max_redirects: 5, tls: { min_version: '1.2' } },
    think_time: { type: 'fixed', mean_ms: 1000 },
  },
  actions: [{ name: 'Home', type: 'http_request', method: 'GET', target: '/' }],
}

describe('withScriptFieldValue', () => {
  it('copies only the objects on the edited path and leaves the rest of the script shared', () => {
    const next = withScriptFieldValue(script, 'config.http.tls.max_version', '1.3')
    expect(next.config.http?.tls).toEqual({ min_version: '1.2', max_version: '1.3' })
    expect(next).not.toBe(script)
    expect(next.config).not.toBe(script.config)
    expect(next.config.http).not.toBe(script.config.http)
    expect(next.actions).toBe(script.actions)
    expect(next.config.think_time).toBe(script.config.think_time)
    expect(script.config.http?.tls).toEqual({ min_version: '1.2' })
  })

  it('creates the objects a path needs and replaces a non-object on the way', () => {
    const withScalar = { ...script, config: { ...script.config, log: 'verbose' } } as unknown as ScriptDefinition
    const next = withScriptFieldValue(withScalar, 'config.log.level', 'extended')
    expect(next.config.log).toEqual({ level: 'extended' })
    expect(withScriptFieldValue(script, 'version', '2.0.0').version).toBe('2.0.0')
  })

  it('reads nested config values and returns undefined when missing', () => {
    expect(readConfigValueAtPath(script.config, 'config.http.tls.min_version')).toBe('1.2')
    expect(readConfigValueAtPath(script.config, 'config.http.tls.max_version')).toBeUndefined()
    expect(readConfigValueAtPath(undefined, 'config.base_url')).toBeUndefined()
  })
})
