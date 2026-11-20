// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import { articleForSection, helpArticles, loadHelpSource } from '../helpContent'
import { ACCESS_VIEWS } from './accessDestinations'
import {
  ACCESS_FIELD_HELP,
  ACCESS_VIEW_HELP,
  describeAccessFieldValues,
  getAccessDestinationHelp,
  getAccessFieldHelp,
  isAccessWorkspaceView,
  resolveAccessFieldFromEventTarget,
} from './accessHelpCatalog'
import { SETTINGS_DESTINATIONS, settingsOwner } from './settingsNavigation'
import { DEFAULT_SETTINGS, normalizeDashboardSystemSettings } from './settingsPageModel'

describe('accessHelpCatalog', () => {
  it('documents all 7 Access workspace views and resolves valid documentation sections', async () => {
    const assertDocsHrefResolves = async (label: string, docsHref?: string) => {
      expect(docsHref, `${label} missing docsHref`).toBeTruthy()
      const query = docsHref!.split('?')[1] || ''
      const params = new URLSearchParams(query)
      const guide = params.get('guide')
      const articleId = params.get('article')
      const section = params.get('section')
      const article = helpArticles.find(candidate => candidate.id === articleId && candidate.area === guide)
      expect(article, `${label}: ${docsHref}`).toBeDefined()
      if (section && article) {
        expect(
          articleForSection(article.path, section, await loadHelpSource(article)),
          `${label}: ${guide}/${articleId}#${section}`,
        ).toBeDefined()
      }
    }

    for (const view of ACCESS_VIEWS) {
      const entry = ACCESS_VIEW_HELP[view]
      expect(entry, `Missing ACCESS_VIEW_HELP for ${view}`).toBeDefined()
      expect(entry.title.trim().length).toBeGreaterThan(0)
      expect(entry.summary.trim().length).toBeGreaterThan(0)
      expect(entry.implications.trim().length).toBeGreaterThan(0)
      expect(entry.docsHref).toBe('#/docs?guide=admin-guide&article=administration&section=the-access-console')
      await assertDocsHrefResolves(view, entry.docsHref)
      expect(getAccessDestinationHelp(view)).toEqual(entry)
      expect(isAccessWorkspaceView(view)).toBe(true)
    }

    const accessOwnedSettings = SETTINGS_DESTINATIONS.filter(
      dest => settingsOwner(dest.id) === 'access' && !dest.sharedAssets,
    )
    expect(accessOwnedSettings.map(d => d.id).sort()).toEqual([
      'audit',
      'authentication',
      'features',
      'imports',
      'redaction',
      'roles',
    ])

    for (const dest of accessOwnedSettings) {
      const help = getAccessDestinationHelp(dest.id)
      expect(help.id).toBe(dest.id)
      expect(help.title.trim().length).toBeGreaterThan(0)
      expect(help.summary.trim().length).toBeGreaterThan(0)
      expect(help.implications.trim().length).toBeGreaterThan(0)
      await assertDocsHrefResolves(dest.id, help.docsHref)
      expect(isAccessWorkspaceView(dest.id)).toBe(false)
    }
  })

  it('resolves Access, Feature Policy, and Settings fields while ignoring plain buttons, links, and tabs', () => {
    const host = document.createElement('div')
    document.body.append(host)
    try {
      const prefix = 'r9'
      host.innerHTML = `
        <div>
          <div data-setting-field="access.users.filters">
            <input id="users-search" />
          </div>
          <button type="button" data-setting-field="access.accounts.preset" id="preset-btn">CI / Runner</button>
          <button type="button" id="plain-btn">Inspect</button>
          <a href="#/docs">Docs</a>
          <button type="button" role="tab" id="tab-btn">Events</button>
          <label data-setting-field="features.domain">
            <select id="feature-domain"></select>
          </label>
          <div data-setting-field="features.toggle">
            <input type="checkbox" id="feature-toggle" />
          </div>
          <select id="${prefix}-auth-mode"></select>
          <input type="checkbox" id="${prefix}-script_imports-allow_source_secret_migration" />
        </div>
      `

      expect(resolveAccessFieldFromEventTarget(host.querySelector('#users-search'))).toEqual({
        key: 'access.users.filters',
        rowIndex: undefined,
      })
      expect(resolveAccessFieldFromEventTarget(host.querySelector('#preset-btn'))).toEqual({
        key: 'access.accounts.preset',
        rowIndex: undefined,
      })
      expect(resolveAccessFieldFromEventTarget(host.querySelector('#plain-btn'))).toBeNull()
      expect(resolveAccessFieldFromEventTarget(host.querySelector('a'))).toBeNull()
      expect(resolveAccessFieldFromEventTarget(host.querySelector('#tab-btn'))).toBeNull()
      expect(resolveAccessFieldFromEventTarget(host.querySelector('#feature-domain'))).toEqual({
        key: 'features.domain',
        rowIndex: undefined,
      })
      expect(resolveAccessFieldFromEventTarget(host.querySelector('#feature-toggle'))).toEqual({
        key: 'features.toggle',
        rowIndex: undefined,
      })
      expect(resolveAccessFieldFromEventTarget(host.querySelector(`#${prefix}-auth-mode`), prefix)).toEqual({
        key: 'auth.mode',
      })
      expect(
        resolveAccessFieldFromEventTarget(
          host.querySelector(`#${prefix}-script_imports-allow_source_secret_migration`),
          prefix,
        ),
      ).toEqual({
        key: 'script_imports.allow_source_secret_migration',
      })
    } finally {
      host.remove()
    }
  })

  it('describes live Access, Feature Policy, and Settings values accurately', () => {
    expect(getAccessFieldHelp('features.toggle')).toBe(ACCESS_FIELD_HELP['features.toggle'])
    expect(getAccessFieldHelp('auth.mode')).toBeDefined()

    expect(
      describeAccessFieldValues(
        { key: 'features.toggle' },
        {
          featureSummary: {
            domainId: 'default',
            domainName: 'Default',
            enabledCount: 0,
            totalCount: 0,
            disabledCount: 0,
            dirty: false,
            loading: true,
          },
        },
      ),
    ).toMatchObject({ currentValueText: 'Loading…', unsaved: false })

    expect(
      describeAccessFieldValues(
        { key: 'features.toggle' },
        {
          featureSummary: {
            domainId: 'payments',
            domainName: 'Payments',
            enabledCount: 10,
            totalCount: 12,
            disabledCount: 2,
            dirty: true,
            loading: false,
          },
        },
      ),
    ).toMatchObject({
      currentValueText: '10/12 features enabled',
      defaultValueText: '12/12 enabled',
      unsaved: true,
      nonDefault: true,
    })

    expect(
      describeAccessFieldValues(
        { key: 'access.users.subject' },
        {
          userDraft: {
            mode: 'edit',
            subject: 'alice-next',
            email: 'alice@example.test',
            displayName: 'Alice',
            bindingCount: 2,
            dirty: true,
            savedSubject: 'alice',
            savedEmail: 'alice@example.test',
            savedDisplayName: 'Alice',
            savedBindingCount: 1,
          },
        },
      ),
    ).toMatchObject({
      currentValueText: 'alice-next',
      savedValueText: 'alice',
      unsaved: true,
      nonDefault: true,
    })

    expect(
      describeAccessFieldValues(
        { key: 'access.accounts.preset' },
        {
          accountDraft: {
            mode: 'create',
            purpose: 'mcp',
            name: 'MCP Reader',
            description: '',
            owner: '',
            contact: '',
            scopeCount: 2,
            globalRoleCount: 0,
            scopedRoleCount: 1,
            expiresAt: '',
            rotationDays: '30',
            dirty: true,
          },
        },
      ),
    ).toMatchObject({
      currentValueText: 'MCP automation',
      defaultValueText: 'CI runner',
      activeOptionValue: 'mcp',
      nonDefault: true,
    })

    expect(
      describeAccessFieldValues(
        { key: 'access.accounts.preset' },
        {
          accountDraft: {
            mode: 'create',
            purpose: 'script_importer',
            name: 'Importer',
            description: '',
            owner: '',
            contact: '',
            scopeCount: 2,
            globalRoleCount: 0,
            scopedRoleCount: 1,
            expiresAt: '',
            rotationDays: '90',
            dirty: true,
          },
        },
      ),
    ).toMatchObject({
      currentValueText: 'Script importer',
      activeOptionValue: 'script_importer',
    })
    expect(getAccessFieldHelp('access.users.bindings')?.options?.map(option => option.value)).not.toContain('domain_admin')

    expect(
      describeAccessFieldValues(
        { key: 'access.accounts.rotation_days' },
        {
          accountDraft: {
            mode: 'edit',
            name: 'CI',
            description: '',
            owner: '',
            contact: '',
            scopeCount: 1,
            globalRoleCount: 0,
            scopedRoleCount: 1,
            expiresAt: '',
            rotationDays: '45',
            dirty: true,
            savedRotationDays: '90',
          },
        },
      ),
    ).toMatchObject({
      currentValueText: '45 days',
      savedValueText: '90 days',
      unsaved: true,
      nonDefault: true,
    })

    expect(
      describeAccessFieldValues(
        { key: 'access.review.queue' },
        { reviewSummary: { totalAttention: 3, usersFlagged: 1, accountsFlagged: 1, denials: 1 } },
      ),
    ).toMatchObject({ currentValueText: '3 items needing review', nonDefault: true })

    const settings = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      auth: { ...DEFAULT_SETTINGS.auth, mode: 'oidc' },
    })
    expect(
      describeAccessFieldValues(
        { key: 'auth.mode' },
        { settings, savedSettings: DEFAULT_SETTINGS },
      ),
    ).toMatchObject({
      activeOptionValue: 'oidc',
      unsaved: true,
      nonDefault: true,
    })

    // Newly added identity & governance help entries + date filters & untouched draft edge cases.
    for (const key of [
      'access.identity.users',
      'access.identity.service_accounts',
      'access.identity.review',
      'access.governance.roles',
      'access.governance.audit',
    ]) {
      expect(getAccessFieldHelp(key), `Missing help entry for ${key}`).toBeDefined()
    }
    expect(
      describeAccessFieldValues({ key: 'access.governance.audit' }, { auditEventCount: 4 }),
    ).toMatchObject({ currentValueText: '4 recent events', unsaved: false })

    // Untouched create preset & edit account forms must not show false Unsaved badges.
    expect(
      describeAccessFieldValues(
        { key: 'access.accounts.description' },
        {
          accountDraft: {
            mode: 'create',
            purpose: 'ci',
            name: 'Nightly CI',
            description: 'CI runs',
            owner: '',
            contact: '',
            scopeCount: 2,
            globalRoleCount: 0,
            scopedRoleCount: 1,
            expiresAt: '',
            rotationDays: '90',
            dirty: false,
            savedName: 'Nightly CI',
            savedDescription: 'CI runs',
            savedScopeCount: 2,
            savedScopedRoleCount: 1,
            savedRotationDays: '90',
          },
        },
      ),
    ).toMatchObject({ unsaved: false })

    expect(
      describeAccessFieldValues(
        { key: 'access.accounts.rotation_days' },
        {
          accountDraft: {
            mode: 'create',
            name: 'Nightly CI',
            description: '',
            owner: '',
            contact: '',
            scopeCount: 1,
            globalRoleCount: 0,
            scopedRoleCount: 0,
            expiresAt: '',
            rotationDays: '90',
            dirty: false,
            savedRotationDays: '90',
          },
        },
      ),
    ).toMatchObject({ currentValueText: '90 days', unsaved: false, nonDefault: false })

    expect(
      describeAccessFieldValues(
        { key: 'access.accounts.rotation_days' },
        {
          accountDraft: {
            mode: 'edit',
            name: 'Existing CI',
            description: '',
            owner: '',
            contact: '',
            scopeCount: 1,
            globalRoleCount: 0,
            scopedRoleCount: 0,
            expiresAt: '2026-12-01T10:00',
            rotationDays: '0',
            dirty: false,
            savedExpiresAt: '2026-12-01T10:00',
            savedRotationDays: '0',
          },
        },
      ),
    ).toMatchObject({ currentValueText: 'Not scheduled', unsaved: false, nonDefault: false })

    expect(
      describeAccessFieldValues(
        { key: 'access.accounts.expires_at' },
        {
          accountDraft: {
            mode: 'edit',
            name: 'Existing CI',
            description: '',
            owner: '',
            contact: '',
            scopeCount: 1,
            globalRoleCount: 0,
            scopedRoleCount: 0,
            expiresAt: '2026-12-01T10:00',
            rotationDays: '0',
            dirty: false,
            savedExpiresAt: '2026-12-01T10:00',
            savedRotationDays: '0',
          },
        },
      ),
    ).toMatchObject({ currentValueText: '2026-12-01T10:00', unsaved: false, nonDefault: true })

    expect(
      describeAccessFieldValues(
        { key: 'access.events.filters' },
        {
          activityFilters: {
            actorSubject: '',
            domainID: '',
            projectID: '',
            action: '',
            outcome: '',
            createdAfter: '2026-11-01T00:00',
            createdBefore: '',
          },
        },
      ),
    ).toMatchObject({ currentValueText: '1 filter active', nonDefault: true })

    // Deployment-restricted non-sysadmin Help inspection must not leak DEFAULT_SETTINGS ('Dev Bypass' / 'Allowed').
    expect(
      describeAccessFieldValues(
        { key: 'auth.mode' },
        {
          deploymentRestricted: true,
          authStatus: { enabled: true, authenticated: true, mode: 'oidc' },
        },
      ),
    ).toMatchObject({
      currentValueText: 'Native OIDC',
      activeOptionValue: 'oidc',
      unsaved: false,
      nonDefault: true,
    })

    expect(
      describeAccessFieldValues(
        { key: 'script_imports.allow_source_secret_migration' },
        {
          deploymentRestricted: true,
          authStatus: { enabled: true, authenticated: true, mode: 'oidc' },
        },
      ),
    ).toMatchObject({
      currentValueText: 'System admin required for policy edit',
      unsaved: false,
      nonDefault: false,
    })
  })
})
