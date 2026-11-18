// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { collectActionThinkTimeEntries } from './runtimeThinkTimeModel'
import { RuntimeContextSummary } from './RuntimeContextSummary'
import type { ScriptDefinition } from '../types/scripts'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const scriptWithMixedThinkTime = (): ScriptDefinition => ({
  name: 'Mixed think time',
  version: '1.0',
  protocol: 'http',
  config: {
    base_url: 'https://example.test',
    think_time: { type: 'fixed', mean_ms: 1000 },
  },
  init: [],
  actions: [
    {
      name: 'Active step',
      type: 'request',
      method: 'GET',
      target: '/active',
      think_time_after: true,
      think_time: { type: 'fixed', mean_ms: 2500 },
    },
    {
      name: 'Control wrapper',
      type: 'control_if',
      target: '',
      control: {
        condition: { expr: 'true' },
        steps: [
          {
            name: 'Inactive nested wait',
            type: 'request',
            method: 'GET',
            target: '/inactive',
            think_time_after: false,
            think_time: { type: 'fixed', mean_ms: 500 },
          },
        ],
      },
    },
  ],
  teardown: [],
})

describe('RuntimeContextSummary & collectActionThinkTimeEntries', () => {
  let host: HTMLDivElement
  let root: Root

  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    host.remove()
  })

  it('counts only active step think-time overrides while preserving inactive waits separately', () => {
    const { active, inactive, all } = collectActionThinkTimeEntries(scriptWithMixedThinkTime())
    expect(active).toHaveLength(1)
    expect(active[0]?.actionName).toBe('Active step')
    expect(active[0]?.path).toBe('actions[0]')
    expect(inactive).toHaveLength(1)
    expect(inactive[0]?.actionName).toBe('Inactive nested wait')
    expect(all).toHaveLength(2)
  })

  it('summarizes active-only think-time overrides in the RuntimeContextSummary header', async () => {
    await act(async () => {
      root.render(<RuntimeContextSummary script={scriptWithMixedThinkTime()} />)
    })

    const summaryText = host.querySelector('.runtime-context-details summary')?.textContent || ''
    expect(summaryText).toContain('1 action overrides think time')
    expect(host.querySelector('ul')).toBeNull()
  })
})
