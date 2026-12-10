import { describe, expect, it } from 'vitest'

import type { TestSummary } from '../types'
import type { ObjectActivityEvent, ObjectActivitySummary } from '../types/objectActivity'
import {
  actorFromEvent,
  actorFromFields,
  actorSearchTerms,
  formatActorSortValue,
  formatActorTooltip,
  formatRailActorText,
  formatTableActorId,
  resolveCreatorAttribution,
  resolveLastEditorAttribution,
  resolveRunByAttribution,
  resolveStartedByAttribution,
  resolveStoppedByAttribution,
} from './objectAttribution'

function makeEvent(overrides: Partial<ObjectActivityEvent> = {}): ObjectActivityEvent {
  return {
    id: 'evt-1',
    project_id: 'proj-1',
    resource_type: 'script',
    resource_id: 'scr-1',
    resource_name: 'Checkout',
    action: 'create',
    actor_type: 'user',
    actor_subject: 'user:alice',
    actor_display_name: 'Alice',
    status: 'success',
    created_at: '2026-05-01T10:00:00Z',
    ...overrides,
  }
}

describe('objectAttribution', () => {
  it('extracts and merges creator and last-editor attribution from events and fallbacks', () => {
    const activity: ObjectActivitySummary = {
      creator: makeEvent({ actor_subject: '  user:alice  ', actor_display_name: ' Alice ', initiated_by: 'github:alice' }),
      last_modifier: makeEvent({
        id: 'evt-2',
        action: 'modify',
        actor_subject: 'user:bob',
        actor_display_name: 'Bob',
        created_at: '2026-05-03T12:00:00Z',
      }),
    }

    expect(actorFromEvent(null)).toBeNull()
    expect(actorFromEvent(makeEvent({ actor_subject: '', actor_display_name: '', created_at: '', actor_type: '' }))).toBeNull()
    expect(resolveCreatorAttribution(activity, { createdAt: '2026-05-01T09:00:00Z' })).toEqual({
      subject: 'user:alice',
      displayName: 'Alice',
      at: '2026-05-01T09:00:00Z',
      actorType: 'user',
      initiatedBy: 'github:alice',
    })
    expect(resolveCreatorAttribution(undefined, { subject: 'user:carol', createdAt: '2026-05-02T00:00:00Z' })).toEqual({
      subject: 'user:carol',
      displayName: undefined,
      at: '2026-05-02T00:00:00Z',
      actorType: undefined,
      initiatedBy: undefined,
    })

    expect(resolveLastEditorAttribution(activity)).toEqual({
      subject: 'user:bob',
      displayName: 'Bob',
      at: '2026-05-03T12:00:00Z',
      actorType: 'user',
      initiatedBy: undefined,
    })
    expect(resolveLastEditorAttribution({
      last_modifier: makeEvent({ id: 'evt-start', action: 'start', resource_type: 'test' }),
    })).toBeNull()
    expect(resolveLastEditorAttribution(undefined, '2026-05-04T00:00:00Z')).toEqual({ at: '2026-05-04T00:00:00Z' })
    expect(resolveLastEditorAttribution(undefined, '')).toBeNull()
  })

  it('resolves run-by, started-by, and stopped-by attribution on TestSummary records', () => {
    const test = {
      id: 'run-1',
      name: 'Peak Run',
      status: 'COMPLETE',
      total_vusers: 20,
      duration: '5m',
      groups: [],
      created_at: '2026-05-10T10:00:00Z',
      started_at: '2026-05-10T10:01:00Z',
      ended_at: '2026-05-10T10:06:00Z',
      created_by_subject: 'user:alice',
      created_by_display_name: 'Alice',
      started_by_subject: 'svc:scheduler',
      started_by_display_name: 'Nightly Scheduler',
      stopped_by_subject: 'user:bob',
      stopped_by_display_name: 'Bob',
    } as TestSummary

    expect(resolveStartedByAttribution(test)).toEqual({
      subject: 'svc:scheduler',
      displayName: 'Nightly Scheduler',
      at: '2026-05-10T10:01:00Z',
    })
    expect(resolveRunByAttribution(test)).toEqual({
      subject: 'svc:scheduler',
      displayName: 'Nightly Scheduler',
      at: '2026-05-10T10:01:00Z',
      actorType: undefined,
      initiatedBy: undefined,
    })
    expect(resolveRunByAttribution({ ...test, started_by_subject: '', started_by_display_name: '' })).toMatchObject({
      subject: 'user:alice',
      displayName: 'Alice',
    })
    expect(resolveStoppedByAttribution(test)).toEqual({
      subject: 'user:bob',
      displayName: 'Bob',
      at: '2026-05-10T10:06:00Z',
    })
  })

  it('formats ID-first table labels, deduplicates identical name/ID in tooltips and rails, and builds search terms', () => {
    const rich = { subject: 'user:alice', displayName: 'Alice', initiatedBy: 'github:alice' }
    const same = { subject: 'dev-mode', displayName: 'dev-mode' }
    const nameOnly = actorFromFields('', 'Release Bot')

    expect(formatTableActorId(rich)).toBe('user:alice')
    expect(formatTableActorId(nameOnly)).toBe('Release Bot')
    expect(formatTableActorId(null)).toBe('—')
    expect(formatActorSortValue(rich)).toBe('user:alice')

    expect(formatRailActorText(rich)).toBe('Alice (user:alice)')
    expect(formatRailActorText(same)).toBe('dev-mode')
    expect(formatRailActorText(null, 'System')).toBe('System')

    expect(formatActorTooltip(rich)).toBe('Alice (user:alice) · Initiated by github:alice')
    expect(formatActorTooltip(same)).toBe('dev-mode')
    expect(formatActorTooltip(null)).toBeUndefined()

    expect(actorSearchTerms(rich)).toEqual(['user:alice', 'Alice', 'github:alice'])
  })
})
