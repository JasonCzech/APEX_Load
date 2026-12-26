import { describe, expect, it } from 'vitest'

import type { RunArchiveReport } from '../../../types'
import devicePatterns from '../__fixtures__/deviceErrorPatterns.json'
import { errorPatternsBlock, snapshotErrorPatterns } from './errorPatterns'
import { REPORT_LIMITS } from './types'
import { context } from './timeErrorsTestFixtures'

const pattern = (index: number, extra: Partial<NonNullable<RunArchiveReport['error_patterns']>[number]> = {}) => ({
  sample: `HTTP 500 on /checkout #${index}`,
  count: 100 - index,
  first_seen: '2026-05-12T20:00:05Z',
  latest_seen: '2026-05-12T20:09:59Z',
  actions: ['Checkout'],
  ...extra,
}) as NonNullable<RunArchiveReport['error_patterns']>[number]

describe('error patterns block', () => {
  it('lists the archive\'s grouped failures in the table\'s columns', async () => {
    const snapshot = await snapshotErrorPatterns(context({ error_patterns: [pattern(1), pattern(2, { actions: [], snapshot: { body: 'x' } as never })] }))
    expect(snapshot.scope).toBe('Whole run · 2 patterns · every population')
    const table = snapshot.tables![0]
    expect(table.columns.map(column => column.label)).toEqual(['Pattern', 'Occurrences', 'First seen', 'Latest seen', 'Actions', 'Snapshot'])
    expect(table.rows[0][0]).toBe('HTTP 500 on /checkout #1')
    expect(table.rows[0][1]).toBe('99')
    expect(table.rows[0][4]).toBe('Checkout')
    expect(table.rows[1][4]).toBe('—')
    expect(table.rows[1][5]).toBe('retained')
    expect(snapshot.notes?.[0]).toMatch(/independent of the selected metric population/)
  })

  // The patterns the server builds of failed device rows whose errors named the
  // device (TestReportsOfFailedDeviceRowsLeaveTheDriversWordsOut).
  it('shows a device row by its plain reason, without the name, serial or udid of the device', async () => {
    const patterns = devicePatterns as unknown as NonNullable<RunArchiveReport['error_patterns']>
    const snapshot = await snapshotErrorPatterns(context({ error_patterns: patterns }))
    expect(snapshot.tables![0].rows.map(row => row[0])).toContain('the device session did not open: the Appium server did not find the device')
    expect(JSON.stringify(snapshot)).not.toMatch(/Jane|DMPXK2ABCDEF|00008103-001A2B3C4D5E6F78/)
  })

  it('caps the table at the report\'s row limit and says so', async () => {
    const many = Array.from({ length: REPORT_LIMITS.tableRows + 5 }, (_, index) => pattern(index))
    const snapshot = await snapshotErrorPatterns(context({ error_patterns: many }))
    expect(snapshot.tables![0].rows).toHaveLength(REPORT_LIMITS.tableRows)
    expect(snapshot.notes?.some(note => note.includes('5 more'))).toBe(true)
  })

  it('is unavailable when no pattern was grouped', () => {
    expect(errorPatternsBlock.available(context({ error_patterns: [] }))).toBe(false)
    expect(errorPatternsBlock.available(context(null))).toBe(false)
  })
})
