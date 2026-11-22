import { describe, expect, it } from 'vitest'

import type { DashboardUser } from '../types'
import { rotationDaysError, rotationDaysValue, userAccessLabels, userMatchesDomain, userMatchesProject, userRoleList } from './accessUtils'

describe('directory user access summaries', () => {
  const project = { id: 'project', domain_id: 'domain', name: 'Checkout', created_at: '', updated_at: '' }
  const domain = { id: 'domain', name: 'Commerce', created_at: '', updated_at: '' }
  const user: DashboardUser = {
    id: 'user', subject: 'entra:tenant:object', active: true, created_at: '', updated_at: '',
    directory_bindings: [
      { id: 'group-grant', user_id: 'user', scope_type: 'domain', scope_id: 'domain', role: 'viewer', source_type: 'group', source_name: 'Commerce readers', created_at: '', updated_at: '' },
      { id: 'app-role-grant', user_id: 'user', scope_type: 'project', scope_id: 'project', role: 'editor', source_type: 'app_role', external_id: 'Checkout.Write', created_at: '', updated_at: '' },
    ],
  }

  it('exposes directory-only roles, scope labels and source names', () => {
    expect(userRoleList(user)).toEqual(['editor', 'viewer'])
    expect(userAccessLabels(user, [project], [domain])).toEqual([
      'Domain: Commerce (Viewer) via Entra security group Commerce readers',
      'Project: Checkout (Editor) via Entra app role Checkout.Write',
    ])
    expect(userMatchesDomain(user, 'domain', [project])).toBe(true)
    expect(userMatchesDomain(user, 'other-domain', [project])).toBe(false)
    expect(userMatchesProject(user, 'project')).toBe(true)
    expect(userMatchesProject(user, 'sibling')).toBe(false)
  })

  it('keeps direct grants and deduplicates role options across sources', () => {
    const withDirect: DashboardUser = {
      ...user,
      bindings: [{ id: 'direct-grant', user_id: 'user', scope_type: 'global', role: 'viewer', created_at: '', updated_at: '' }],
    }
    expect(userRoleList(withDirect)).toEqual(['editor', 'viewer'])
    expect(userAccessLabels(withDirect, [project], [domain])).toContain('Global: Global (Viewer)')
  })
})

describe('service-account rotation interval', () => {
  it('reports invalid values instead of silently replacing them with 90 days', () => {
    expect(rotationDaysError('-5')).toContain('1 or more')
    expect(rotationDaysError('2.5')).toContain('whole number')
    expect(rotationDaysError('0')).toContain('1 or more')
    expect(rotationDaysError('')).toBe('')
    expect(rotationDaysError('30')).toBe('')
    expect(rotationDaysValue('')).toBe(90)
    expect(rotationDaysValue('30')).toBe(30)
  })

  it('lets an existing account turn rotation reminders off with 0, but not leave the field blank', () => {
    expect(rotationDaysError('0', { allowZero: true })).toBe('')
    expect(rotationDaysValue('0', { allowZero: true })).toBe(0)
    expect(rotationDaysError('', { allowZero: true })).toContain('0 turns rotation reminders off')
    expect(rotationDaysError('-1', { allowZero: true })).toContain('0 or more')
  })
})
