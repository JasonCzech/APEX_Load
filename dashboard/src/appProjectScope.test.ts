import { expect, it } from 'vitest'
import type { DashboardAuthStatus, Project } from './types'
import { scriptEditorAuthority } from './appProjectScope'

const project = { id: 'checkout', domain_id: 'shop' } as Project
const user = { subject: 'alice', project_roles: { checkout: ['editor'], billing: ['viewer'] } }
const auth: DashboardAuthStatus = { enabled: true, authenticated: true, mode: 'oidc', provider: 'entra', user }

it('keeps the same editor authority when only another project changes', () => {
  const current = scriptEditorAuthority(auth, project)
  expect(current).toBeDefined()
  expect(scriptEditorAuthority({ ...auth, user: { ...user, project_roles: { checkout: ['editor'] } } }, project)).toBe(current)
})

it('invalidates the editor scope on identity, role, project or session changes', () => {
  const current = scriptEditorAuthority(auth, project)
  for (const change of [{ subject: 'bob' }, { project_roles: {} }, { global_roles: ['system_admin'] },
    { domain_roles: { shop: ['viewer'] } }, { application_repository_roles: { app: ['viewer'] } }]) {
    expect(scriptEditorAuthority({ ...auth, user: { ...user, ...change } }, project)).not.toBe(current)
  }
  expect(scriptEditorAuthority(auth, { ...project, id: 'other' })).not.toBe(current)
  expect(scriptEditorAuthority({ ...auth, authenticated: false }, project)).toBeUndefined()
  expect(scriptEditorAuthority(undefined, project)).toBeUndefined()
  expect(scriptEditorAuthority(auth, null)).toBeUndefined()
})
