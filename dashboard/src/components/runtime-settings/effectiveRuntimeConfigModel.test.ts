import { describe, expect, it } from 'vitest'
import { DEFAULT_REPLAY_OPTIONS } from '../scriptEditorState'
import type { ScriptDefinition } from '../../types/scripts'
import { buildEffectiveRuntimeConfigModel, formatEffectiveRuntimeValue, SECRET_MASK } from './effectiveRuntimeConfigModel'

const baseScript = (): ScriptDefinition => ({
  name: 'Checkout',
  version: '1.0',
  protocol: 'http',
  config: {
    base_url: 'https://shop.example.test',
    think_time: { type: 'fixed', mean_ms: 1500 },
    error_handling: { continue_on_error: false },
    log: { level: 'info' },
  },
  actions: [],
})

describe('effectiveRuntimeConfigModel', () => {
  it('resolves explicit script values, debug quick options, and session overrides across canonical groups', () => {
    const model = buildEffectiveRuntimeConfigModel({
      script: baseScript(),
      debugOptions: {
        ...DEFAULT_REPLAY_OPTIONS,
        ignoreThinkTime: true,
        afterFailure: 'continue',
        runtimeOverrides: {
          log_level: '',
          auto_transactions: '',
          http: { connect_timeout_ms: 5000 },
        },
      },
    })

    expect(model.totalOverriddenCount).toBeGreaterThanOrEqual(3)

    const thinkIgnore = model.overriddenFields.find(field => field.overridePath === 'think_time.ignore')
    expect(thinkIgnore?.source).toBe('debug-option')
    expect(thinkIgnore?.effectiveValue).toBe(true)

    const continueOnError = model.overriddenFields.find(field => field.overridePath === 'error_handling.continue_on_error')
    expect(continueOnError?.source).toBe('debug-option')
    expect(continueOnError?.effectiveValue).toBe(true)

    const connectTimeout = model.overriddenFields.find(field => field.overridePath === 'http.connect_timeout_ms')
    expect(connectTimeout?.source).toBe('session-override')
    expect(connectTimeout?.effectiveValue).toBe(5000)
  })

  it('masks sensitive catalog fields and formats values safely', () => {
    const script = baseScript()
    script.config.http = { auth: { type: 'bearer', token: 'top-secret-bearer' } }

    const model = buildEffectiveRuntimeConfigModel({
      script,
      debugOptions: DEFAULT_REPLAY_OPTIONS,
    })

    const tokenField = model.groups
      .flatMap(group => group.fields)
      .find(field => field.overridePath === 'http.auth.token')

    expect(tokenField?.sensitive).toBe(true)
    expect(tokenField?.effectiveValue).toBe(SECRET_MASK)
    expect(formatEffectiveRuntimeValue('raw-secret-value', true)).toBe(SECRET_MASK)
    expect(formatEffectiveRuntimeValue(undefined)).toBe('Default / unset')
    expect(formatEffectiveRuntimeValue(true)).toBe('Enabled')
    expect(formatEffectiveRuntimeValue(false)).toBe('Disabled')
  })
})
