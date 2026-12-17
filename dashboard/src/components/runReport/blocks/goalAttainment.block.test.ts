import { describe, expect, it } from 'vitest'

import { goalAttainmentBlock, snapshotGoalAttainment } from './goalAttainment'
import { context, RUN_START } from './timeErrorsTestFixtures'

const attainment = {
  target_average_tps: 100,
  achieved_average_tps: 96,
  window_seconds: 10,
  tolerance_pct: 10,
  windows: 30,
  within_windows: 28,
  over_windows: 0,
  under_windows: 2,
}

describe('goal attainment block', () => {
  it('says whole run when the report covers the whole run', async () => {
    const snapshot = await snapshotGoalAttainment(context({ overview: { goal_attainment: attainment } } as never))
    expect(snapshot.scope).toBe('Goal attainment · 10-second windows · ±10% · whole run')
    expect(snapshot.facts?.find(fact => fact.label === 'Windows on target')?.value).toBe('28 of 30 within ±10%')
  })

  it('names the interval scope the windowed report covers, not the whole run', async () => {
    const report = {
      overview: { goal_attainment: attainment },
      interval_scope: { from: new Date(RUN_START + 60_000).toISOString(), to: new Date(RUN_START + 300_000).toISOString(), vusers_min: 10 },
    }
    const snapshot = await snapshotGoalAttainment(context(report as never))
    expect(snapshot.scope).toBe('Goal attainment · 10-second windows · ±10% · Window 0:01:00–0:05:00 from run start · VUsers ≥ 10')
    expect(snapshot.scope).not.toContain('whole run')
  })

  it('says when the asked-for slice had not loaded, and that selected items do not narrow it', async () => {
    const ctx = context({ overview: { goal_attainment: attainment } } as never, {
      intervalScope: { from: new Date(RUN_START).toISOString() },
      filters: { selected: ['Login'], all: ['Login'], groups: [], allGroups: [], displayName: (name: string) => name, groupsOf: () => [] } as never,
    })
    const snapshot = await snapshotGoalAttainment(ctx)
    expect(snapshot.notes?.some(note => note.includes('were not applied') || note.includes('was not applied'))).toBe(true)
    expect(snapshot.notes?.some(note => note.includes('do not narrow the goal attainment'))).toBe(true)
  })

  it('is available only for a run with a target', () => {
    expect(goalAttainmentBlock.available(context({ overview: { goal_attainment: attainment } } as never))).toBe(true)
    expect(goalAttainmentBlock.available(context({ overview: {} } as never))).toBe(false)
  })
})
