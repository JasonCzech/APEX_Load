// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'
import {
  buildConfiguredSettingsSummary,
  filterConfiguredSettingsGroups,
} from './settingsConfiguredSummaryModel'
import { DEFAULT_SETTINGS, normalizeDashboardSystemSettings } from './settingsPageModel'
import type { Domain, Project } from '../types'

const sampleDomain: Domain = {
  id: 'dom-1',
  name: 'Payments',
  description: 'Core payment flows',
  created_at: '',
  updated_at: '',
}

const sampleProject: Project = {
  id: 'proj-1',
  domain_id: 'dom-1',
  name: 'Checkout',
  created_at: '',
  updated_at: '',
  settings: {
    max_concurrent_tests: 8,
    redaction_rules: [{ name: 'Card', pattern: '4[0-9]{15}', replacement: '[CARD]' }],
  },
}

describe('settingsConfiguredSummaryModel', () => {
  it('keeps personal mode scoped strictly to browser preferences and account summary', () => {
    const summary = buildConfiguredSettingsSummary({
      mode: 'personal',
      theme: 'solarized-dark',
      personalPreferences: { tableRows: 25, motion: 'reduce' },
      wordWrap: false,
      desktopSurface: false,
      authStatus: {
        enabled: true,
        mode: 'local',
        authenticated: true,
        provider_name: 'Local directory',
        user: { subject: 'local:op', display_name: 'Operator', email: 'op@example.test', global_roles: [] },
      },
    })

    expect(summary.deploymentState).toBe('omitted')
    expect(summary.groups.map(g => g.id)).toEqual(['personal'])
    const entries = summary.groups[0].entries
    expect(entries.map(e => e.key)).toEqual([
      'personal.theme',
      'personal.motion',
      'personal.table_rows',
      'personal.word_wrap',
      'personal.account.summary',
    ])
    expect(entries.find(e => e.key === 'personal.account.summary')?.canJump).toBe(false)
    expect(entries.find(e => e.key === 'personal.account.summary')?.valueText).toContain('Operator')
    expect(JSON.stringify(summary)).not.toContain('Authentication')

    const desktopSummary = buildConfiguredSettingsSummary({
      mode: 'personal',
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
      desktopSurface: true,
      desktopNotificationsEnabled: true,
    })
    expect(desktopSummary.groups[0].entries.some(e => e.key === 'personal.desktop_notifications')).toBe(true)
  })

  it('never fabricates deployment settings while loading or when loadFailed is true', () => {
    const loadingSummary = buildConfiguredSettingsSummary({
      mode: 'workspace',
      loading: true,
      selectedDomain: sampleDomain,
      selectedProject: sampleProject,
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })
    expect(loadingSummary.deploymentState).toBe('loading')
    expect(loadingSummary.groups.map(g => g.id)).toEqual(['personal', 'workspaces'])

    const failedSummary = buildConfiguredSettingsSummary({
      mode: 'workspace',
      loadFailed: true,
      selectedDomain: sampleDomain,
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })
    expect(failedSummary.deploymentState).toBe('unavailable')
    expect(failedSummary.groups.map(g => g.id)).toEqual(['personal', 'workspaces'])
  })

  it('tracks live unsaved drafts, pool quotas, redaction rules, redacts tokens, and gates non-admin jumps', () => {
    const saved = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      notifications: {
        webhooks: [
          { name: 'Grafana Ops', format: 'grafana', url: 'https://grafana.example', enabled: true, has_api_token: true },
        ],
      },
    })
    const draft = normalizeDashboardSystemSettings({
      ...saved,
      general: { ...saved.general, max_concurrent_tests: 42 },
      notifications: {
        webhooks: [
          {
            name: 'Grafana Ops',
            format: 'grafana',
            url: 'https://grafana.example',
            enabled: true,
            has_api_token: true,
            api_token: 'glsa_do_not_expose',
          },
        ],
      },
    })

    const fullAdmin = buildConfiguredSettingsSummary({
      mode: 'workspace',
      canManageSystem: true,
      settings: draft,
      savedSettings: saved,
      selectedDomain: sampleDomain,
      domainDraftName: 'Payments',
      domainDraftDescription: 'Updated domain desc',
      selectedProject: sampleProject,
      projectDraftName: 'Checkout',
      projectDraftMaxConcurrentTests: '8',
      projectDraftRules: [
        { name: 'Card', pattern: '4[0-9]{15}', replacement: '[CARD]' },
        { name: '', pattern: '   ', replacement: '' },
      ],
      poolQuotaDraftDirty: true,
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })

    expect(fullAdmin.deploymentState).toBe('ready')
    const allEntries = fullAdmin.groups.flatMap(g => g.entries)
    expect(allEntries.find(e => e.key === 'general.max_concurrent_tests')?.unsaved).toBe(true)
    expect(allEntries.find(e => e.key === 'domain.description')?.unsaved).toBe(true)
    expect(allEntries.find(e => e.key === 'project.pool_quotas')?.unsaved).toBe(true)
    expect(allEntries.find(e => e.key === 'project.pool_quotas')?.canJump).toBe(true)
    // Blank rule draft is ignored by normalizeProjectRedactionRules so it isn't marked dirty.
    expect(allEntries.find(e => e.key === 'project.redaction_rules')?.unsaved).toBe(false)
    expect(allEntries.find(e => e.key === 'auth.mode')?.canJump).toBe(true)

    const tokenEntry = allEntries.find(e => e.key === 'notifications.webhooks.api_token')
    expect(tokenEntry?.valueText).toBe('Pending token edit')
    expect(tokenEntry?.unsaved).toBe(true)
    expect(JSON.stringify(fullAdmin)).not.toContain('glsa_do_not_expose')

    const limitedUser = buildConfiguredSettingsSummary({
      mode: 'workspace',
      canManageSystem: false,
      settings: draft,
      savedSettings: saved,
      selectedDomain: sampleDomain,
      selectedProject: sampleProject,
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })
    const limitedEntries = limitedUser.groups.flatMap(g => g.entries)
    expect(limitedEntries.find(e => e.key === 'project.pool_quotas')?.canJump).toBe(false)
    expect(limitedEntries.find(e => e.key === 'schedule_defaults.approval_policy')?.canJump).toBe(false)
    expect(limitedEntries.find(e => e.key === 'schedule_defaults.blackout_window')?.canJump).toBe(false)
    expect(limitedEntries.find(e => e.key === 'auth.mode')?.canJump).toBe(false)
    expect(limitedEntries.find(e => e.key === 'script_imports.allow_source_secret_migration')?.canJump).toBe(false)

    // In-place pattern edit on same rule count still marks project.redaction_rules as unsaved.
    const ruleEdit = buildConfiguredSettingsSummary({
      mode: 'workspace',
      canManageSystem: true,
      settings: draft,
      savedSettings: saved,
      selectedDomain: sampleDomain,
      selectedProject: sampleProject,
      projectDraftRules: [{ name: 'Card', pattern: '5[0-9]{15}', replacement: '[CARD]' }],
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })
    const ruleEditEntries = ruleEdit.groups.flatMap(g => g.entries)
    expect(ruleEditEntries.find(e => e.key === 'project.pool_quotas')?.domSelector).toBe(
      '[data-setting-field="project.pool_quotas"] .pp-list input:not(:disabled), [data-setting-field="project.pool_quotas"] .pp-toolbar select:not(:disabled)',
    )
    expect(ruleEditEntries.find(e => e.key === 'project.redaction_rules')?.unsaved).toBe(true)
    expect(ruleEditEntries.find(e => e.key === 'project.redaction_rules')?.domSelector).toContain('.project-redaction-rule-list input')
    expect(ruleEditEntries.find(e => e.key === 'thresholds.phase_latency')?.domSelector).toBe(
      '#settings-section-thresholds .phase-latency-rules button:not(:disabled)',
    )

    const populatedPhaseSummary = buildConfiguredSettingsSummary({
      mode: 'workspace',
      canManageSystem: true,
      settings: normalizeDashboardSystemSettings({
        ...draft,
        thresholds: {
          ...draft.thresholds,
          phase_latency: [{ phase: 'connect', percentile: 95, max_ms: 500 }],
        },
      }),
      savedSettings: saved,
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })
    expect(populatedPhaseSummary.groups.flatMap(g => g.entries).find(e => e.key === 'thresholds.phase_latency')?.domSelector).toBe(
      '#settings-section-thresholds .phase-latency-rules .phase-latency-rule select',
    )

    const emptyWebhooksSummary = buildConfiguredSettingsSummary({
      mode: 'workspace',
      canManageSystem: true,
      settings: normalizeDashboardSystemSettings(DEFAULT_SETTINGS),
      savedSettings: normalizeDashboardSystemSettings(DEFAULT_SETTINGS),
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })
    expect(emptyWebhooksSummary.groups.flatMap(g => g.entries).find(e => e.id === 'notifications.webhooks.summary')?.domSelector).toBe(
      '#settings-integrations-panel-notifications [data-setting-add="notifications.webhooks"]',
    )

    const onlyUnsaved = filterConfiguredSettingsGroups(fullAdmin.groups, '', 'unsaved')
    expect(onlyUnsaved.flatMap(g => g.entries).every(e => e.unsaved)).toBe(true)

    const searchMaxConcurrent = filterConfiguredSettingsGroups(fullAdmin.groups, 'concurrent 42', 'all')
    expect(searchMaxConcurrent.flatMap(g => g.entries).map(e => e.key)).toContain('general.max_concurrent_tests')
  })

  it('formats webhook labels and handles blank, reverted, and grouped reservation drafts', () => {
    const saved = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    saved.notifications.webhooks = [
      {
        name: 'Pager',
        format: 'slack',
        url: 'https://hooks.slack.com/services/T/B/X',
        has_api_token: false,
        enabled: true,
      },
    ]
    saved.capacity_planning.reservations = [
      { project_id: 'proj-1', reserved_generators: 2 },
      { project_id: 'proj-1', reserved_generators: 1500 },
    ]

    const blankDraft = normalizeDashboardSystemSettings(saved)
    const blankSummary = buildConfiguredSettingsSummary({
      mode: 'workspace',
      canManageSystem: true,
      settings: blankDraft,
      savedSettings: saved,
      projects: [sampleProject],
      capacityFieldDrafts: {
        'capacity_planning.reservations.0.reserved_generators': '',
      },
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })
    const blankEntries = blankSummary.groups.flatMap(g => g.entries)
    expect(blankEntries.find(e => e.id === 'notifications.webhooks.0.url')?.label).toBe('Pager (Slack Block Kit)')

    const blankRes = blankEntries.find(e => e.id === 'capacity_planning.reservations.0')
    expect(blankRes?.valueText).toContain('Blank (invalid)')
    expect(blankRes?.unsaved).toBe(true)
    expect(blankRes?.savedValueText).toContain('2 gen')

    const largeRes = blankEntries.find(e => e.id === 'capacity_planning.reservations.1')
    expect(largeRes?.valueText).toContain('1,500 gen')
    expect(largeRes?.unsaved).toBe(false)

    // Reverting a reservation draft back to the saved integer clears unsaved status even if the draft string remains present.
    const revertedSummary = buildConfiguredSettingsSummary({
      mode: 'workspace',
      canManageSystem: true,
      settings: blankDraft,
      savedSettings: saved,
      projects: [sampleProject],
      capacityFieldDrafts: {
        'capacity_planning.reservations.0.reserved_generators': '2',
      },
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })
    const revertedRes = revertedSummary.groups.flatMap(g => g.entries).find(e => e.id === 'capacity_planning.reservations.0')
    expect(revertedRes?.valueText).toContain('2 gen')
    expect(revertedRes?.unsaved).toBe(false)
    expect(revertedRes?.savedValueText).toBeUndefined()
  })

  it('includes AI agent fields in Connections with sensitive key summary', () => {
    const saved = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    const edited = {
      ...saved,
      ai_agent: {
        ...saved.ai_agent!,
        enabled: true,
        provider: 'gemini',
        model: 'gemini-2.5-pro',
        has_stored_api_key: true,
        timeout_seconds: undefined,
      },
    }

    const summary = buildConfiguredSettingsSummary({
      mode: 'workspace',
      canManageSystem: true,
      settings: edited,
      savedSettings: saved,
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })
    const connections = summary.groups.find(g => g.id === 'connections')
    expect(connections).toBeTruthy()
    const entries = connections!.entries
    expect(entries.find(e => e.key === 'ai_agent.provider')).toMatchObject({
      valueText: 'Google Gemini API',
      unsaved: true,
      savedValueText: 'OpenAI-compatible REST API',
    })
    expect(entries.find(e => e.key === 'ai_agent.stored_api_key')).toMatchObject({
      valueText: 'Key saved',
      sensitive: true,
      unsaved: true,
      nonDefault: true,
      savedValueText: undefined,
    })
    expect(entries.find(e => e.key === 'ai_agent.timeout_seconds')).toMatchObject({
      valueText: '30 s',
      unsaved: false,
      savedValueText: undefined,
    })
    expect(entries.find(e => e.key === 'ai_agent.system_prompt')?.domSelector).toBe('[data-setting-field="ai_agent.system_prompt"] textarea')
  })

  it('tracks equal-length in-place edits on phase_latency and notifications.webhooks.events in summary unsavedCount', () => {
    const saved = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    saved.thresholds.phase_latency = [{ phase: 'connect', percentile: 95, max_ms: 500 }]
    saved.notifications.webhooks = [
      {
        name: 'Ops',
        format: 'slack',
        url: 'https://hooks.slack.com/services/T/B/X',
        events: ['test_failed'],
        has_api_token: false,
        enabled: true,
      },
    ]

    const edited = normalizeDashboardSystemSettings(saved)
    edited.thresholds.phase_latency = [{ phase: 'connect', percentile: 95, max_ms: 250 }]
    edited.notifications.webhooks = [
      {
        name: 'Ops',
        format: 'slack',
        url: 'https://hooks.slack.com/services/T/B/X',
        events: ['test_stopped'],
        has_api_token: false,
        enabled: true,
      },
    ]

    const summary = buildConfiguredSettingsSummary({
      mode: 'workspace',
      canManageSystem: true,
      settings: edited,
      savedSettings: saved,
      theme: 'dark',
      personalPreferences: { tableRows: 10, motion: 'system' },
      wordWrap: true,
    })
    const entries = summary.groups.flatMap(g => g.entries)
    expect(summary.unsavedCount).toBe(2)
    expect(entries.find(e => e.key === 'thresholds.phase_latency')).toMatchObject({
      unsaved: true,
      valueText: '1 rule',
      savedValueText: '1 rule',
    })
    expect(entries.find(e => e.id === 'notifications.webhooks.0.events')).toMatchObject({
      unsaved: true,
      valueText: '1 selected',
      savedValueText: '1 selected',
      domSelector: '[data-setting-field="notifications.webhooks.events"][data-setting-row-index="0"] select',
    })
  })

  it('tracks webhook name, format, Dynatrace metadata, and newly added default webhook rows as unsaved', () => {
    const baseInput = {
      mode: 'workspace' as const,
      canManageSystem: true,
      theme: 'dark' as const,
      personalPreferences: { tableRows: 10 as const, motion: 'system' as const },
      wordWrap: true,
    }

    const saved = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    saved.notifications.webhooks = [
      {
        name: 'Ops',
        format: 'dynatrace',
        url: 'https://dt.example.com/api/v2/events/ingest',
        events: ['test_failed'],
        timeout_minutes: 15,
        entity_selector: 'type(HOST)',
        has_api_token: true,
        enabled: true,
      },
    ]

    const renameOnly = normalizeDashboardSystemSettings(saved)
    renameOnly.notifications.webhooks[0].name = 'Ops Primary'
    const renameSummary = buildConfiguredSettingsSummary({ ...baseInput, settings: renameOnly, savedSettings: saved })
    expect(renameSummary.unsavedCount).toBe(1)
    expect(renameSummary.groups.flatMap(g => g.entries).find(e => e.id === 'notifications.webhooks.0.url')).toMatchObject({
      label: 'Ops Primary (Dynatrace Events API v2)',
      unsaved: true,
      savedValueText: 'Ops (Dynatrace Events API v2) · https://dt.example.com/api/v2/events/ingest',
    })

    const formatOnly = normalizeDashboardSystemSettings(saved)
    formatOnly.notifications.webhooks[0].format = 'slack'
    const formatSummary = buildConfiguredSettingsSummary({ ...baseInput, settings: formatOnly, savedSettings: saved })
    expect(formatSummary.unsavedCount).toBe(1)
    expect(formatSummary.groups.flatMap(g => g.entries).find(e => e.id === 'notifications.webhooks.0.url')?.unsaved).toBe(true)

    const timeoutOnly = normalizeDashboardSystemSettings(saved)
    timeoutOnly.notifications.webhooks[0].timeout_minutes = 30
    const timeoutSummary = buildConfiguredSettingsSummary({ ...baseInput, settings: timeoutOnly, savedSettings: saved })
    expect(timeoutSummary.unsavedCount).toBe(1)
    expect(timeoutSummary.groups.flatMap(g => g.entries).find(e => e.id === 'notifications.webhooks.0.timeout_minutes')).toMatchObject({
      unsaved: true,
      valueText: '30 min',
      savedValueText: '15 min',
    })

    const selectorOnly = normalizeDashboardSystemSettings(saved)
    selectorOnly.notifications.webhooks[0].entity_selector = 'type(SERVICE)'
    const selectorSummary = buildConfiguredSettingsSummary({ ...baseInput, settings: selectorOnly, savedSettings: saved })
    expect(selectorSummary.unsavedCount).toBe(1)
    expect(selectorSummary.groups.flatMap(g => g.entries).find(e => e.id === 'notifications.webhooks.0.entity_selector')).toMatchObject({
      unsaved: true,
      valueText: 'type(SERVICE)',
      savedValueText: 'type(HOST)',
    })

    const noSavedHooks = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    const addedDefaultHook = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    addedDefaultHook.notifications.webhooks = [
      { name: '', format: 'slack', url: '', events: [], enabled: true, has_api_token: false },
    ]
    const addedSummary = buildConfiguredSettingsSummary({ ...baseInput, settings: addedDefaultHook, savedSettings: noSavedHooks })
    expect(addedSummary.unsavedCount).toBe(3)
    const addedEntries = addedSummary.groups.flatMap(g => g.entries)
    expect(addedEntries.find(e => e.id === 'notifications.webhooks.0.url')).toMatchObject({
      unsaved: true,
      savedValueText: undefined,
    })
    expect(addedEntries.find(e => e.id === 'notifications.webhooks.0.events')?.unsaved).toBe(true)
    expect(addedEntries.find(e => e.id === 'notifications.webhooks.0.enabled')?.unsaved).toBe(true)

    // Removing one saved row while keeping earlier row(s) unchanged must still increment unsavedCount.
    const twoSaved = normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    twoSaved.notifications.webhooks = [
      { name: 'Primary', format: 'slack', url: 'https://hooks.slack.com/services/A', has_api_token: false, enabled: true },
      { name: 'Secondary', format: 'slack', url: 'https://hooks.slack.com/services/B', has_api_token: false, enabled: true },
    ]
    twoSaved.capacity_planning.reservations = [
      { project_id: 'proj-1', reserved_generators: 2 },
      { project_id: 'proj-1', reserved_generators: 4 },
    ]
    const partialDeleted = normalizeDashboardSystemSettings(twoSaved)
    partialDeleted.notifications.webhooks = [twoSaved.notifications.webhooks[0]]
    partialDeleted.capacity_planning.reservations = [twoSaved.capacity_planning.reservations[0]]

    const partialDeleteSummary = buildConfiguredSettingsSummary({
      ...baseInput,
      settings: partialDeleted,
      savedSettings: twoSaved,
      projects: [sampleProject],
    })
    expect(partialDeleteSummary.unsavedCount).toBe(2)
    const partialEntries = partialDeleteSummary.groups.flatMap(g => g.entries)
    expect(partialEntries.find(e => e.id === 'notifications.webhooks.removed')).toMatchObject({
      key: 'notifications.webhooks',
      destinationId: 'notifications',
      domSelector: '#settings-integrations-panel-notifications [data-setting-add="notifications.webhooks"]',
      unsaved: true,
      valueText: '1 webhook removed',
      savedValueText: '2 saved webhooks',
    })
    expect(partialEntries.find(e => e.id === 'capacity_planning.reservations.removed')).toMatchObject({
      key: 'capacity_planning.reservations',
      destinationId: 'allocations',
      domSelector: '[data-testid="capacity-reservations"] > button',
      unsaved: true,
      valueText: '1 allocation removed',
      savedValueText: '2 saved allocations',
    })
  })
})
