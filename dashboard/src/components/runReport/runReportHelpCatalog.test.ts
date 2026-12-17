import { describe, expect, it } from 'vitest'

import { getRunReportDefaultHelpTopic, getRunReportHelpTopic } from './runReportHelpCatalog'

describe('runReportHelpCatalog', () => {
  it('explains the goal attainment card instead of falling back to the area default', () => {
    const topic = getRunReportHelpTopic('goal-attainment', 'performance')
    expect(topic.id).toBe('goal-attainment')
    expect(topic).not.toBe(getRunReportDefaultHelpTopic('performance'))
    const text = [topic.summary, ...(topic.points ?? [])].join(' ')
    for (const phrase of ['Target', 'passed transactions', 'passed and failed', 'tolerance', 'Windows on target', 'calibrat']) {
      expect(text).toContain(phrase)
    }
  })
})
