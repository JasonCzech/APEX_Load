import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'

import { ScenarioNameMeta } from './ScenarioRowSummary'
import type { StoredScenario } from '../types'

const scenario: StoredScenario = {
  id: 'scn-1',
  name: 'Checkout',
  duration: '1m',
  scripts: [],
  created_at: '2026-11-01T00:00:00Z',
  updated_at: '2026-11-01T00:00:00Z',
  script_count: 0,
}

describe('ScenarioNameMeta', () => {
  it('flags a scenario whose stored runtime settings this controller cannot use', () => {
    const html = renderToStaticMarkup(<ScenarioNameMeta scenario={{ ...scenario, runtime_settings_issues: ['group[0] runtime settings: unknown runtime override field "kafka.future_field"'] }} />)
    expect(html).toContain('data-testid="scenario-runtime-settings-issues"')
    expect(html).toContain('Runtime settings need repair')
    expect(html).toContain('kafka.future_field')
  })

  it('shows no flag for a scenario with usable runtime settings', () => {
    expect(renderToStaticMarkup(<ScenarioNameMeta scenario={scenario} />)).not.toContain('scenario-runtime-settings-issues')
  })
})
