// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import { SETTINGS_DESTINATIONS, settingsOwner } from './settingsNavigation'
import { DEFAULT_SETTINGS, normalizeDashboardSystemSettings } from './settingsPageModel'
import {
  describeSelectedSettingValues,
  formatCatalogNumber,
  formatCatalogOptionLabel,
  formatWebhookTokenState,
  getDestinationHelp,
  resolveSettingFieldFromEventTarget,
  SETTINGS_DESTINATION_HELP,
  SETTINGS_FIELD_HELP,
} from './settingsHelpCatalog'

describe('settingsHelpCatalog', () => {
  it('documents every settings/access destination and all personal sections', () => {
    const inPageIds = SETTINGS_DESTINATIONS
      .filter(dest => settingsOwner(dest.id) !== 'shared-assets')
      .map(dest => dest.id)

    for (const id of [
      ...inPageIds,
      'personal-appearance',
      'personal-workspace',
      'personal-notifications',
      'personal-account',
    ]) {
      const entry = SETTINGS_DESTINATION_HELP[id]
      expect(entry, `Missing SETTINGS_DESTINATION_HELP entry for ${id}`).toBeDefined()
      expect(entry.title.trim().length).toBeGreaterThan(0)
      expect(entry.summary.trim().length).toBeGreaterThan(0)
      expect(entry.implications.trim().length).toBeGreaterThan(0)
    }

    for (const personalId of [
      'personal-appearance',
      'personal-workspace',
      'personal-notifications',
      'personal-account',
    ]) {
      const entry = SETTINGS_DESTINATION_HELP[personalId]
      expect(entry.title).not.toContain('Authentication')
      expect(entry.summary).not.toContain('Authentication')
      expect(entry.implications).not.toContain('Authentication')
    }
  })

  it('does not promise scheduled archive pruning: retention runs only on Plan/Apply', () => {
    const texts = [
      SETTINGS_DESTINATION_HELP.retention.summary,
      SETTINGS_DESTINATION_HELP.retention.implications,
      ...['archive_retention.enabled', 'archive_retention.default_retention_days', 'archive_retention.har_retention_days']
        .flatMap(key => [SETTINGS_FIELD_HELP[key].whatItDoes, SETTINGS_FIELD_HELP[key].implications ?? '']),
    ]
    for (const text of texts) {
      expect(text).not.toMatch(/\bautomat(ed|ic|ically)\b/i)
      expect(text).not.toMatch(/next retention run/i)
    }
    expect(SETTINGS_DESTINATION_HELP.retention.implications).toMatch(/only when someone runs Apply Retention/)
  })

  it('says that device evidence past its window is no longer served and deleted', () => {
    const entry = SETTINGS_FIELD_HELP['archive_retention.device_evidence_retention_days']
    expect(entry.whatItDoes).toContain('device logs')
    expect(entry.implications).toContain('APEX deletes the files from the run archive')
    expect(entry.implications).toContain('cannot be brought back')
    expect(entry.implications).toContain('compliance class')
    expect(entry.implications).toContain('audit log')
    expect(entry.implications).toContain('a later start waits only for the rest of that hour, and at least 5 minutes')
    expect(entry.bounds).toContain('-1')
  })

  it('says beside the retention switch that device files are deleted while it is off', () => {
    for (const text of [
      SETTINGS_DESTINATION_HELP.retention.implications,
      SETTINGS_FIELD_HELP['archive_retention.enabled'].implications,
      SETTINGS_FIELD_HELP['archive_retention.device_evidence_retention_days'].implications,
    ]) {
      expect(text).toMatch(/even when (it|Retention Enabled) is off/)
      expect(text).not.toContain('Pruning is not scheduled')
    }
  })

  it('falls back cleanly for unknown destination IDs', () => {
    const fallback = getDestinationHelp('unknown-panel-id')
    expect(fallback.id).toBe('unknown-panel-id')
    expect(fallback.title.length).toBeGreaterThan(0)
    expect(fallback.summary.length).toBeGreaterThan(0)
  })

  it('resolves controls via fieldDomId prefix, static IDs, data attributes, labels, and ignores plain buttons', () => {
    const host = document.createElement('div')
    document.body.append(host)
    try {
      const prefix = 'r0'
      host.innerHTML = `
        <div>
          <label for="${prefix}-general-max_concurrent_tests">Max concurrent tests</label>
          <input id="${prefix}-general-max_concurrent_tests" />
          <input id="personal-theme" />
          <div data-setting-field="github.client_id">
            <input id="gh-client-id" />
          </div>
          <div data-setting-field="notifications.webhooks.url" data-setting-row-index="2">
            <input />
          </div>
          <div role="group" aria-labelledby="${prefix}-schedule_defaults-blackout_window">
            <input id="${prefix}-schedule_defaults-blackout" />
          </div>
          <input id="${prefix}-capacity_planning-reservations-1-pool_id" />
          <select id="${prefix}-thresholds-phase_latency-0-p95_ms"></select>
          <button type="button" id="save-btn">Save</button>
          <button type="button" data-setting-field="project.redaction_rules" id="add-rule">Add Rule</button>
          <a href="#/docs">Docs</a>
        </div>
      `

      expect(resolveSettingFieldFromEventTarget(host.querySelector(`#${prefix}-general-max_concurrent_tests`), prefix)).toEqual({
        key: 'general.max_concurrent_tests',
      })
      expect(resolveSettingFieldFromEventTarget(host.querySelector('label'), prefix)).toEqual({
        key: 'general.max_concurrent_tests',
      })
      expect(resolveSettingFieldFromEventTarget(host.querySelector('#personal-theme'), prefix)).toEqual({
        key: 'personal.theme',
      })
      expect(resolveSettingFieldFromEventTarget(host.querySelector('#gh-client-id'), prefix)).toEqual({
        key: 'github.client_id',
      })
      expect(resolveSettingFieldFromEventTarget(host.querySelector('[data-setting-row-index="2"] input'), prefix)).toEqual({
        key: 'notifications.webhooks.url',
        rowIndex: 2,
      })
      expect(resolveSettingFieldFromEventTarget(host.querySelector(`#${prefix}-schedule_defaults-blackout`), prefix)).toEqual({
        key: 'schedule_defaults.blackout_window',
      })
      expect(resolveSettingFieldFromEventTarget(host.querySelector('[role="group"]'), prefix)).toEqual({
        key: 'schedule_defaults.blackout_window',
      })
      expect(resolveSettingFieldFromEventTarget(host.querySelector(`#${prefix}-capacity_planning-reservations-1-pool_id`), prefix)).toEqual({
        key: 'capacity_planning.reservations.pool_id',
        rowIndex: 1,
      })
      expect(resolveSettingFieldFromEventTarget(host.querySelector(`#${prefix}-thresholds-phase_latency-0-p95_ms`), prefix)).toEqual({
        key: 'thresholds.phase_latency',
        rowIndex: 0,
      })
      expect(resolveSettingFieldFromEventTarget(host.querySelector('#save-btn'), prefix)).toBeNull()
      expect(resolveSettingFieldFromEventTarget(host.querySelector('a'), prefix)).toBeNull()
      expect(resolveSettingFieldFromEventTarget(host.querySelector('#add-rule'), prefix)).toEqual({
        key: 'project.redaction_rules',
        rowIndex: undefined,
      })
    } finally {
      host.remove()
    }
  })

  it('resolves saved, draft, default, and option states without leaking webhook tokens', () => {
    const saved = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      general: { ...DEFAULT_SETTINGS.general, max_concurrent_tests: 12 },
      auth: { ...DEFAULT_SETTINGS.auth, mode: 'oidc' },
      notifications: {
        webhooks: [
          { format: 'grafana', url: 'https://grafana.example/api', enabled: true, has_api_token: true },
        ],
      },
    })
    const draft = normalizeDashboardSystemSettings({
      ...saved,
      general: { ...saved.general, max_concurrent_tests: 24 },
      notifications: {
        webhooks: [
          {
            format: 'grafana',
            url: 'https://grafana.example/api',
            enabled: true,
            has_api_token: true,
            api_token: 'super-secret-token-value',
          },
        ],
      },
    })

    const concurrent = describeSelectedSettingValues(
      { key: 'general.max_concurrent_tests' },
      { settings: draft, savedSettings: saved },
    )
    expect(concurrent.currentValueText).toBe('24')
    expect(concurrent.savedValueText).toBe('12')
    expect(concurrent.defaultValueText).toBe('10')
    expect(concurrent.unsaved).toBe(true)
    expect(concurrent.nonDefault).toBe(true)

    const authMode = describeSelectedSettingValues(
      { key: 'auth.mode' },
      { settings: draft, savedSettings: saved },
    )
    expect(authMode.activeOptionValue).toBe('oidc')
    expect(SETTINGS_FIELD_HELP['auth.mode'].options?.some(opt => opt.value === 'oidc')).toBe(true)

    expect(formatWebhookTokenState(undefined)).toBe('Not set')
    expect(formatWebhookTokenState({ has_api_token: true })).toBe('Token saved')
    expect(formatWebhookTokenState({ has_api_token: true, api_token: 'raw-secret' })).toBe('Pending token edit')

    const tokenDetails = describeSelectedSettingValues(
      { key: 'notifications.webhooks.api_token', rowIndex: 0 },
      { settings: draft, savedSettings: saved },
    )
    expect(tokenDetails.currentValueText).toBe('Pending token edit')
    expect(tokenDetails.currentValueText).not.toContain('super-secret-token-value')
    expect(tokenDetails.savedValueText).toBeUndefined()
    expect(tokenDetails.defaultValueText).toBeUndefined()
    expect(tokenDetails.unsaved).toBe(true)

    const personalTheme = describeSelectedSettingValues(
      { key: 'personal.theme' },
      { theme: 'solarized-dark' },
    )
    expect(personalTheme.currentValueText).toBe('Solarized Dark')
    expect(personalTheme.activeOptionValue).toBe('solarized-dark')
    expect(personalTheme.nonDefault).toBe(true)
  })

  it('normalizes commas, units, empty quotas/rules, in-place rule edits, and loading/unavailable states without false dirty or default badges', () => {
    const base = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      general: { ...DEFAULT_SETTINGS.general, usage_snapshot_interval_seconds: 0 },
    })
    expect(
      describeSelectedSettingValues(
        { key: 'capacity_planning.generator.max_vusers' },
        {
          settings: base,
          savedSettings: base,
          capacityFieldDrafts: { 'capacity_planning.generator.max_vusers': '10000' },
        },
      ),
    ).toMatchObject({
      currentValueText: '10,000 VUsers',
      unsaved: false,
      nonDefault: false,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'general.usage_snapshot_interval_seconds' },
        {
          settings: base,
          savedSettings: base,
          capacityFieldDrafts: { 'general.usage_snapshot_interval_seconds': '0' },
        },
      ),
    ).toMatchObject({
      currentValueText: '0 s (disabled)',
      unsaved: false,
      nonDefault: false,
    })

    const savedProject = {
      id: 'proj-1',
      domain_id: 'dom-1',
      name: 'Checkout',
      created_at: '',
      updated_at: '',
      settings: {
        max_vusers: 5000,
        max_test_duration_minutes: 60,
        redaction_rules: [{ pattern: 'secret=[a-z]+', replacement: '[MASK]' }],
      },
    }
    expect(
      describeSelectedSettingValues(
        { key: 'project.max_test_duration_minutes' },
        { selectedProject: savedProject, projectDraftMaxTestDurationMinutes: '60' },
      ),
    ).toMatchObject({ currentValueText: '60 min', unsaved: false, nonDefault: true })

    expect(
      describeSelectedSettingValues(
        { key: 'project.max_vusers' },
        { selectedProject: savedProject, projectDraftMaxVUsers: '5000' },
      ),
    ).toMatchObject({ currentValueText: '5,000', unsaved: false, nonDefault: true })

    expect(
      describeSelectedSettingValues(
        { key: 'project.pool_quotas' },
        { selectedProject: { ...savedProject, settings: {} }, poolQuotaDraftDirty: false },
      ),
    ).toMatchObject({ currentValueText: 'None', unsaved: false, nonDefault: false })

    expect(
      describeSelectedSettingValues(
        { key: 'project.pool_quotas' },
        { selectedProject: { ...savedProject, settings: {} }, poolQuotaDraftDirty: true },
      ),
    ).toMatchObject({
      currentValueText: 'Pending edits',
      savedValueText: 'None',
      unsaved: true,
      nonDefault: true,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'project.redaction_rules' },
        { selectedProject: { ...savedProject, settings: {} }, projectDraftRules: [] },
      ),
    ).toMatchObject({
      currentValueText: '0 custom rules',
      defaultValueText: '0 custom rules',
      unsaved: false,
      nonDefault: false,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'project.redaction_rules' },
        {
          selectedProject: savedProject,
          projectDraftRules: [{ name: '', pattern: 'token=[0-9]+', replacement: '[MASK]' }],
        },
      ),
    ).toMatchObject({
      currentValueText: '1 custom rule',
      savedValueText: '1 custom rule',
      unsaved: true,
      nonDefault: true,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'auth.mode' },
        { deploymentState: 'loading' },
      ),
    ).toMatchObject({
      currentValueText: 'Loading…',
      savedValueText: undefined,
      activeOptionValue: undefined,
      unsaved: false,
      nonDefault: false,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'auth.mode' },
        { deploymentState: 'unavailable' },
      ),
    ).toMatchObject({
      currentValueText: 'Unavailable',
      savedValueText: undefined,
      activeOptionValue: undefined,
      unsaved: false,
      nonDefault: false,
    })
  })

  it('formats friendly option labels, singular 1 units, and normalized GitHub list drafts', () => {
    expect(formatCatalogOptionLabel('notifications.webhooks.format', 'slack')).toBe('Slack Block Kit')
    expect(formatCatalogOptionLabel('github.automation_mode', 'app_oauth_pat')).toBe('App, OAuth, PAT')

    expect(formatCatalogNumber(1, 'days')).toBe('1 day')
    expect(formatCatalogNumber(2, 'days')).toBe('2 days')
    expect(formatCatalogNumber(1, 'samples')).toBe('1 sample')
    expect(formatCatalogNumber(1, 'slots')).toBe('1 slot')
    expect(formatCatalogNumber(1, 'cores')).toBe('1 core')
    expect(formatCatalogNumber(1, 'VUsers')).toBe('1 VUser')
    expect(formatCatalogNumber(1500, 'VUsers')).toBe('1,500 VUsers')

    const settings = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    settings.notifications.webhooks = [
      {
        name: 'Ops Slack',
        format: 'slack',
        url: 'https://hooks.slack.com/services/T/B/X',
        has_api_token: false,
        enabled: true,
      },
    ]
    settings.github.automation_mode = 'app_oauth_pat'

    expect(
      describeSelectedSettingValues(
        { key: 'notifications.webhooks.format', rowIndex: 0 },
        { settings, savedSettings: settings },
      ),
    ).toMatchObject({
      currentValueText: 'Slack Block Kit',
      activeOptionValue: 'slack',
      unsaved: false,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'github.automation_mode' },
        { settings, savedSettings: settings },
      ),
    ).toMatchObject({
      currentValueText: 'App, OAuth, PAT',
      activeOptionValue: 'app_oauth_pat',
      unsaved: false,
    })

    const savedProject = {
      id: 'proj-gh',
      domain_id: 'dom-1',
      name: 'Payments',
      created_at: '',
      updated_at: '',
      settings: {
        github: {
          allowed_repos: ['org/a', 'org/b'],
          allowed_branches: ['main', 'release/*'],
        },
      },
    }

    expect(
      describeSelectedSettingValues(
        { key: 'project.github.allowed_repos' },
        {
          selectedProject: savedProject,
          projectDraftGitHubAllowedRepos: 'org/a,org/b',
        },
      ),
    ).toMatchObject({
      currentValueText: 'org/a, org/b',
      unsaved: false,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'project.github.allowed_branches' },
        {
          selectedProject: savedProject,
          projectDraftGitHubAllowedBranches: 'main,release/*',
        },
      ),
    ).toMatchObject({
      currentValueText: 'main, release/*',
      unsaved: false,
    })
  })

  it('resolves AI agent options, blank numeric drafts, and sensitive stored API key states', () => {
    const saved = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    const edited = normalizeDashboardSystemSettings({
      ...saved,
      ai_agent: {
        ...saved.ai_agent!,
        enabled: true,
        provider: 'anthropic',
        has_stored_api_key: true,
        timeout_seconds: undefined,
      },
    })

    expect(
      describeSelectedSettingValues(
        { key: 'ai_agent.provider' },
        { settings: saved, savedSettings: saved },
      ),
    ).toMatchObject({
      currentValueText: 'OpenAI-compatible REST API',
      activeOptionValue: 'openai_compatible',
      unsaved: false,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'ai_agent.provider' },
        { settings: edited, savedSettings: saved },
      ),
    ).toMatchObject({
      currentValueText: 'Anthropic Messages API',
      savedValueText: 'OpenAI-compatible REST API',
      activeOptionValue: 'anthropic',
      unsaved: true,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'ai_agent.stored_api_key' },
        { settings: saved, savedSettings: saved },
      ),
    ).toMatchObject({
      currentValueText: 'Not set',
      savedValueText: undefined,
      defaultValueText: undefined,
      unsaved: false,
      nonDefault: false,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'ai_agent.stored_api_key' },
        { settings: edited, savedSettings: saved },
      ),
    ).toMatchObject({
      currentValueText: 'Key saved',
      savedValueText: undefined,
      defaultValueText: undefined,
      unsaved: true,
      nonDefault: true,
    })

    // Blank optional AI agent numeric inputs fall back to defaults rather than showing an error state.
    const blankTimeoutDraft = {
      ...saved,
      ai_agent: {
        ...saved.ai_agent!,
        timeout_seconds: undefined,
        max_tokens: undefined,
      },
    }
    expect(
      describeSelectedSettingValues(
        { key: 'ai_agent.timeout_seconds' },
        { settings: blankTimeoutDraft, savedSettings: saved },
      ),
    ).toMatchObject({
      currentValueText: '30 s',
      defaultValueText: '30 s',
      unsaved: false,
    })
    expect(
      describeSelectedSettingValues(
        { key: 'ai_agent.max_tokens' },
        { settings: blankTimeoutDraft, savedSettings: saved },
      ),
    ).toMatchObject({
      currentValueText: '2,048',
      defaultValueText: '2,048',
      unsaved: false,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'personal.desktop_notifications' },
        { desktopNotificationsEnabled: true },
      ),
    ).toMatchObject({
      currentValueText: 'Enabled',
      defaultValueText: 'Enabled',
      unsaved: false,
      nonDefault: false,
    })
    expect(
      describeSelectedSettingValues(
        { key: 'personal.desktop_notifications' },
        { desktopNotificationsEnabled: false },
      ),
    ).toMatchObject({
      currentValueText: 'Disabled',
      defaultValueText: 'Enabled',
      unsaved: false,
      nonDefault: true,
    })

    // Equal-length in-place edits on phase_latency and notifications.webhooks.events must still report unsaved.
    const baseline = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    baseline.thresholds.phase_latency = [{ phase: 'connect', percentile: 95, max_ms: 500 }]
    baseline.notifications.webhooks = [
      {
        name: 'Ops',
        format: 'slack',
        url: 'https://hooks.slack.com/services/T/B/X',
        events: ['test_failed'],
        has_api_token: false,
        enabled: true,
      },
    ]
    const modifiedSameCount = normalizeDashboardSystemSettings(baseline)
    modifiedSameCount.thresholds.phase_latency = [{ phase: 'connect', percentile: 95, max_ms: 250 }]
    modifiedSameCount.notifications.webhooks = [
      {
        name: 'Ops',
        format: 'slack',
        url: 'https://hooks.slack.com/services/T/B/X',
        events: ['test_stopped'],
        has_api_token: false,
        enabled: true,
      },
    ]

    expect(
      describeSelectedSettingValues(
        { key: 'thresholds.phase_latency' },
        { settings: modifiedSameCount, savedSettings: baseline },
      ),
    ).toMatchObject({
      currentValueText: '1 rule',
      savedValueText: '1 rule',
      unsaved: true,
    })

    expect(
      describeSelectedSettingValues(
        { key: 'notifications.webhooks.events', rowIndex: 0 },
        { settings: modifiedSameCount, savedSettings: baseline },
      ),
    ).toMatchObject({
      currentValueText: '1 selected',
      savedValueText: '1 selected',
      unsaved: true,
    })

    // Newly added indexed rows must mark unsaved: true without fabricating a Saved value.
    const emptyHooks = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    const withNewDefaultHook = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    withNewDefaultHook.notifications.webhooks = [
      { name: '', format: 'slack', url: '', events: [], has_api_token: false, enabled: true },
    ]
    expect(
      describeSelectedSettingValues(
        { key: 'notifications.webhooks.url', rowIndex: 0 },
        { settings: withNewDefaultHook, savedSettings: emptyHooks },
      ),
    ).toMatchObject({
      currentValueText: 'Not set',
      savedValueText: undefined,
      unsaved: true,
    })
  })
})
