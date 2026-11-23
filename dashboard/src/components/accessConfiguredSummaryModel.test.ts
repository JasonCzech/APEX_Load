// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import {
  buildConfiguredAccessSummary,
  filterConfiguredSettingsGroups,
} from './accessConfiguredSummaryModel'
import { DEFAULT_SETTINGS, normalizeDashboardSystemSettings } from './settingsPageModel'

describe('accessConfiguredSummaryModel', () => {
  it('builds all 4 Access summary groups and enforces RBAC gating for non-system-admins', () => {
    const restricted = buildConfiguredAccessSummary({
      canManageSystem: false,
      canManageProjects: true,
      canUseUsers: true,
      canManageUserLifecycle: false,
      canManageServiceAccounts: false,
      authStatus: {
        enabled: true,
        authenticated: true,
        mode: 'local',
        user: { subject: 'padmin', display_name: 'Project Admin', global_roles: [] },
      },
      accessCounts: { users: 7 },
      selectedProject: {
        id: 'proj-1',
        domain_id: 'default',
        name: 'Checkout',
        created_at: '',
        updated_at: '',
        settings: {
          redaction_rules: [{ name: 'Token', pattern: 'tok_[0-9]+', replacement: '[MASK]' }],
        },
      },
    })

    expect(restricted.deploymentState).toBe('omitted')
    expect(restricted.groups.map(g => g.id)).toEqual([
      'identity-posture',
      'authentication',
      'governance',
      'project-protection',
    ])

    const allRestricted = restricted.groups.flatMap(g => g.entries)
    expect(allRestricted.find(e => e.id === 'access.identity.users')?.valueText).toBe('7 users')
    expect(allRestricted.find(e => e.id === 'access.identity.service_accounts')).toBeUndefined()
    expect(allRestricted.find(e => e.id === 'access.identity.review')).toBeUndefined()
    expect(allRestricted.find(e => e.key === 'auth.mode')?.canJump).toBe(false)
    expect(allRestricted.find(e => e.id === 'features.toggle')).toBeUndefined()
    expect(allRestricted.find(e => e.key === 'project.redaction_rules')?.canJump).toBe(true)
    expect(allRestricted.find(e => e.key === 'project.redaction_rules')?.nonDefault).toBe(true)
  })

  it('tracks live featureSummary, deployment auth/import settings, and supports search & filters', () => {
    const saved = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      auth: { ...DEFAULT_SETTINGS.auth, mode: 'oidc', issuer_url: 'https://idp.example', client_id: 'dash' },
    })
    const draft = normalizeDashboardSystemSettings({
      ...saved,
      script_imports: { ...saved.script_imports, allow_source_secret_migration: true },
    })

    const summary = buildConfiguredAccessSummary({
      canManageSystem: true,
      canManageProjects: true,
      canUseUsers: true,
      canManageUserLifecycle: true,
      canManageServiceAccounts: true,
      authStatus: {
        enabled: true,
        authenticated: true,
        mode: 'oidc',
        user: { subject: 'admin', display_name: 'Alice Admin', global_roles: ['system_admin'] },
      },
      accessCounts: { users: 4, accounts: 2, reviewAttention: 1 },
      settings: draft,
      savedSettings: saved,
      featureSummary: {
        domainId: 'default',
        domainName: 'Default',
        enabledCount: 10,
        totalCount: 12,
        disabledCount: 2,
        dirty: true,
        loading: false,
      },
      auditEventCount: 5,
      userDraftDirty: true,
    })

    expect(summary.deploymentState).toBe('ready')
    expect(summary.unsavedCount).toBeGreaterThanOrEqual(3)

    const entries = summary.groups.flatMap(g => g.entries)
    expect(entries.find(e => e.id === 'access.identity.review')?.valueText).toBe('1 item needing review')
    expect(entries.find(e => e.id === 'features.toggle')?.valueText).toBe('10 of 12 enabled (Default)')
    expect(entries.find(e => e.id === 'features.toggle')?.unsaved).toBe(true)
    expect(entries.find(e => e.key === 'auth.issuer_url')?.canJump).toBe(true)
    expect(entries.find(e => e.id === 'access.governance.audit')?.valueText).toBe('5 recent events')

    const unsavedOnly = filterConfiguredSettingsGroups(summary.groups, '', 'unsaved')
    expect(unsavedOnly.flatMap(g => g.entries).map(e => e.id)).toContain('features.toggle')
    expect(unsavedOnly.flatMap(g => g.entries).map(e => e.id)).toContain('script_imports.allow_source_secret_migration')

    const searchAudit = filterConfiguredSettingsGroups(summary.groups, '5 recent', 'all')
    expect(searchAudit.flatMap(g => g.entries).map(e => e.id)).toEqual(['access.governance.audit'])
  })

  it('reports loading and unavailable deployment states without fabricating defaults', () => {
    const loadingSummary = buildConfiguredAccessSummary({
      canManageSystem: true,
      loading: true,
      canUseUsers: true,
    })
    expect(loadingSummary.deploymentState).toBe('loading')
    expect(loadingSummary.groups.flatMap(g => g.entries).find(e => e.key === 'auth.mode')?.canJump).toBe(false)

    const failedSummary = buildConfiguredAccessSummary({
      canManageSystem: true,
      loadFailed: true,
      canUseUsers: true,
    })
    expect(failedSummary.deploymentState).toBe('unavailable')
    expect(failedSummary.groups.flatMap(g => g.entries).find(e => e.key === 'auth.mode')?.valueText).toBe('Unavailable')
  })

  it('omits 403 DEFAULT_SETTINGS errors for non-system-admins, gates governance jumps, and targets focusable selectors', () => {
    const nonSysAdmin403 = buildConfiguredAccessSummary({
      canManageSystem: false,
      canAccessSecurityPolicies: true,
      canManageProjects: true,
      canUseUsers: true,
      canManageServiceAccounts: true,
      canManageUserLifecycle: true,
      authStatus: {
        enabled: true,
        authenticated: true,
        mode: 'oidc',
        user: { subject: 'dom-admin', display_name: 'Domain Admin', global_roles: [] },
      },
      settings: DEFAULT_SETTINGS,
      savedSettings: DEFAULT_SETTINGS,
      loadFailed: true,
    })

    expect(nonSysAdmin403.deploymentState).toBe('omitted')
    const entries403 = nonSysAdmin403.groups.flatMap(g => g.entries)
    expect(entries403.find(e => e.key === 'auth.mode')?.valueText).toBe('Native OIDC')
    expect(entries403.find(e => e.id === 'access.identity.users')?.domSelector).toBe('[data-access-section-heading="users"]')
    expect(entries403.find(e => e.id === 'access.identity.service_accounts')?.domSelector).toBe('[data-access-section-heading="accounts"]')
    expect(entries403.find(e => e.id === 'access.identity.review')?.domSelector).toBe('[data-access-section-heading="review"]')
    expect(entries403.find(e => e.id === 'access.identity.review')?.canJump).toBe(false)
    expect(entries403.find(e => e.id === 'access.governance.audit')?.domSelector).toBe(
      '#settings-governance-panel-recent-audit-events input[name="action"]',
    )
    expect(entries403.find(e => e.id === 'access.governance.roles')?.canJump).toBe(true)
    expect(entries403.find(e => e.id === 'access.governance.audit')?.canJump).toBe(false)

    const withAudit = buildConfiguredAccessSummary({
      canManageSystem: false,
      canAccessSecurityPolicies: true,
      canManageProjects: false,
      canViewAudit: true,
    })
    expect(withAudit.groups.flatMap(g => g.entries).find(e => e.id === 'access.governance.audit')?.canJump).toBe(true)

    const withActivity = buildConfiguredAccessSummary({
      canManageSystem: false,
      canAccessSecurityPolicies: true,
      canManageProjects: true,
      canUseUsers: true,
      canManageUserLifecycle: true,
      canViewUserActivity: true,
    })
    const activityEntries = withActivity.groups.flatMap(g => g.entries)
    expect(activityEntries.find(e => e.id === 'access.identity.review')?.canJump).toBe(true)
    const activityAuditEntry = activityEntries.find(e => e.id === 'access.governance.audit')
    expect(activityAuditEntry).toEqual(expect.objectContaining({
      label: 'Audit events',
      destinationId: 'events',
      domSelector: '[data-access-section-heading="events"]',
      canJump: true,
    }))

    const operatorNoPolicies = buildConfiguredAccessSummary({
      canManageSystem: false,
      canAccessSecurityPolicies: false,
      canManageProjects: false,
      canUseUsers: true,
    })
    const operatorEntries = operatorNoPolicies.groups.flatMap(g => g.entries)
    expect(operatorEntries.find(e => e.id === 'access.governance.roles')?.canJump).toBe(false)
    expect(operatorEntries.find(e => e.id === 'access.governance.audit')?.canJump).toBe(false)

    const auditOnly = buildConfiguredAccessSummary({
      canManageSystem: false,
      canAccessSecurityPolicies: false,
      canManageProjects: false,
      canUseUsers: false,
      canViewAudit: true,
    })
    const auditOnlyEntries = auditOnly.groups.flatMap(g => g.entries)
    expect(auditOnlyEntries.find(e => e.id === 'access.governance.audit')?.canJump).toBe(true)
    expect(auditOnlyEntries.find(e => e.id === 'access.governance.roles')?.canJump).toBe(false)
  })

  it('preserves loading state while effective access is still loading before marking deployment restricted', () => {
    const stillLoading = buildConfiguredAccessSummary({
      canManageSystem: false,
      canReadSystemSettings: false,
      loading: true,
      loadFailed: false,
      canUseUsers: true,
    })
    expect(stillLoading.deploymentState).toBe('loading')
    expect(stillLoading.groups.flatMap(g => g.entries).find(e => e.key === 'auth.mode')?.valueText).toBe('Loading…')
  })
})
