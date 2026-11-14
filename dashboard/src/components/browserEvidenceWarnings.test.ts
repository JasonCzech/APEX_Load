import { describe, expect, it } from 'vitest'

import { browserEvidenceWarningMessages } from './browserEvidenceWarnings'

describe('browserEvidenceWarningMessages', () => {
  it('explains HAR and screenshots withheld for run secrets and ignores other codes', () => {
    expect(browserEvidenceWarningMessages({ warnings: ['browser_har_unavailable_har_runtime_secrets', 'browser_screenshot_unavailable_runtime_secrets', 'browser_network_tasks_dropped'] })).toEqual([
      'No HAR was recorded: this run uses secrets (a project secret or a typed override credential stored as a run secret).',
      'Screenshots were not kept: this run uses secrets (a project secret or a typed override credential stored as a run secret).',
    ])
    expect(browserEvidenceWarningMessages(undefined)).toEqual([])
    expect(browserEvidenceWarningMessages({ warnings: 'browser_screenshot_unavailable_runtime_secrets' })).toEqual([])
  })
})
