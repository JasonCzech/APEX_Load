import { beforeEach, describe, expect, it } from 'vitest'
import {
  capacityDraftIssues,
  containsRedactedWebhookUrlPlaceholder,
  DEFAULT_SETTINGS,
  describeSettingsSaveError,
  noteServerAuthPosture,
  normalizeDashboardSystemSettings,
  trustedProxyGateConfigured,
  reservationPoolIssues,
  reservationUsageSummary,
  settingsIssuesBySection,
  settingsIssuesForDestination,
  settingsIssuesForField,
  shiftIndexedRecordOnRemove,
  splitListDraft,
  updateNotificationWebhookDraft,
  usesDefaultGeneratorCapacity,
  validateOptionalPositiveInteger,
  validateProjectQuotaField,
  validateSettings,
  validateSettingsDetailed,
} from './settingsPageModel'

describe('settingsPageModel', () => {
  // The saved auth posture is module state latched from server payloads, so
  // reset it between cases instead of depending on declaration order.
  beforeEach(() => {
    noteServerAuthPosture(DEFAULT_SETTINGS.auth)
  })

  it('splitListDraft trims comma-separated values and drops blanks', () => {
    expect(splitListDraft('a, b ,,  ,d')).toEqual(['a', 'b', 'd'])
    expect(splitListDraft('   ')).toEqual([])
  })

  it('invalidates an opaque Dynatrace token only when its destination changes', () => {
    const webhook = {
      name: 'Dynatrace', enabled: true, url: 'https://old.example/api/v2/events/ingest',
      format: 'dynatrace' as const, events: [], api_token: '', has_api_token: true,
    }

    expect(updateNotificationWebhookDraft(webhook, { name: 'Renamed' }).has_api_token).toBe(true)
    expect(updateNotificationWebhookDraft(webhook, { url: 'https://new.example/api/v2/events/ingest' }).has_api_token).toBe(false)
    expect(updateNotificationWebhookDraft(webhook, { format: 'slack' }).has_api_token).toBe(false)
    expect(updateNotificationWebhookDraft(webhook, {
      url: 'https://new.example/api/v2/events/ingest', api_token: 'replacement-token',
    }).has_api_token).toBe(true)
  })

  it('validateOptionalPositiveInteger accepts blank and positives, rejects others', () => {
    expect(validateOptionalPositiveInteger('Limit', '')).toBe('')
    expect(validateOptionalPositiveInteger('Limit', '5')).toBe('')
    expect(validateOptionalPositiveInteger('Limit', '0')).not.toBe('')
    expect(validateOptionalPositiveInteger('Limit', '-2')).not.toBe('')
    expect(validateOptionalPositiveInteger('Limit', 'abc')).not.toBe('')
  })

  it('validateProjectQuotaField allows blank, rejects negative/non-numeric', () => {
    expect(validateProjectQuotaField('Quota', '')).toBe('')
    expect(validateProjectQuotaField('Quota', '10')).toBe('')
    expect(validateProjectQuotaField('Quota', '-1')).not.toBe('')
    expect(validateProjectQuotaField('Quota', 'x')).not.toBe('')
  })

  it('validateSettings returns no errors for the default settings', () => {
    expect(validateSettings(DEFAULT_SETTINGS)).toEqual([])
  })

  it('normalizes missing client app settings to disabled promotion', () => {
    const normalized = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      client_app: undefined as unknown as typeof DEFAULT_SETTINGS.client_app,
    })
    expect(normalized.client_app.availability).toBe('disabled')
  })

  it('defaults client software downloads to enabled', () => {
    expect(DEFAULT_SETTINGS.client_downloads.enabled).toBe(true)
  })

  it('normalizes missing client downloads settings to enabled', () => {
    const normalized = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      client_downloads: undefined as unknown as typeof DEFAULT_SETTINGS.client_downloads,
    })
    expect(normalized.client_downloads.enabled).toBe(true)
  })

  it('preserves an explicit client downloads disable', () => {
    const normalized = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      client_downloads: { enabled: false },
    })
    expect(normalized.client_downloads.enabled).toBe(false)
  })

  it('usesDefaultGeneratorCapacity is true for the defaults', () => {
    expect(usesDefaultGeneratorCapacity(DEFAULT_SETTINGS)).toBe(true)
  })

  it('normalize preserves a configured powerbi section (dropping it would wipe the stored config on save)', () => {
    const normalized = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      powerbi: {
        enabled: true,
        tenant_id: 'tenant-1',
        client_id: 'client-1',
        client_secret_env_var: 'APEXLOAD_POWERBI_CLIENT_SECRET',
        workspace_id: '11111111-2222-3333-4444-555555555555',
        dashboard_base_url: 'https://apexload.example.com',
      },
    })
    expect(normalized.powerbi?.enabled).toBe(true)
    expect(normalized.powerbi?.tenant_id).toBe('tenant-1')
    expect(normalized.powerbi?.workspace_id).toBe('11111111-2222-3333-4444-555555555555')
    expect(normalized.powerbi?.timeout_seconds).toBe(30)
    // Fields absent from DEFAULT_SETTINGS.powerbi must still round-trip; a
    // refactor to an explicit field-list normalize would wipe them silently.
    expect(normalized.powerbi?.dashboard_base_url).toBe('https://apexload.example.com')
  })

  it('normalize tolerates a missing powerbi section', () => {
    const normalized = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      powerbi: undefined,
    })
    expect(normalized.powerbi?.enabled).toBe(false)
  })

  it('validates enabled powerbi settings', () => {
    const invalid = validateSettings({
      ...DEFAULT_SETTINGS,
      powerbi: { ...DEFAULT_SETTINGS.powerbi!, enabled: true, workspace_id: 'not-a-guid' },
    })
    expect(invalid.some(error => error.includes('Power BI publishing requires'))).toBe(true)
    expect(invalid.some(error => error.includes('workspace ID must be a GUID'))).toBe(true)

    const badTimeout = validateSettings({
      ...DEFAULT_SETTINGS,
      powerbi: { ...DEFAULT_SETTINGS.powerbi!, timeout_seconds: -5 },
    })
    expect(badTimeout.some(error => error.includes('Power BI timeout'))).toBe(true)

    const valid = validateSettings({
      ...DEFAULT_SETTINGS,
      powerbi: {
        ...DEFAULT_SETTINGS.powerbi!,
        enabled: true,
        tenant_id: 'tenant-1',
        client_id: 'client-1',
        client_secret_env_var: 'APEXLOAD_POWERBI_CLIENT_SECRET',
        workspace_id: '11111111-2222-3333-4444-555555555555',
      },
    })
    expect(valid).toEqual([])
  })

  it('normalizes and validates confluence governance settings while preserving explicit false booleans', () => {
    const normalized = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      confluence: {
        enabled: false,
        allow_data_center: true,
        allow_cloud: false,
        allowed_hosts: ['wiki.azure.internal'],
        approved_private_cidrs: ['10.20.0.0/16'],
        timeout_seconds: 45,
        max_attachment_mb: 25,
        allow_html_attachments: false,
      },
    })
    expect(normalized.confluence?.enabled).toBe(false)
    expect(normalized.confluence?.allow_data_center).toBe(true)
    expect(normalized.confluence?.allow_cloud).toBe(false)
    expect(normalized.confluence?.allow_html_attachments).toBe(false)
    expect(normalized.confluence?.timeout_seconds).toBe(45)
    expect(normalized.confluence?.max_attachment_mb).toBe(25)

    const invalid = validateSettings({
      ...DEFAULT_SETTINGS,
      confluence: {
        ...DEFAULT_SETTINGS.confluence!,
        timeout_seconds: 2,
        max_attachment_mb: 100,
        public_base_url: 'https://user:pass@apex.internal?bad=1',
      },
    })
    expect(invalid.some(error => error.includes('Confluence timeout'))).toBe(true)
    expect(invalid.some(error => error.includes('max attachment size'))).toBe(true)
    expect(invalid.some(error => error.includes('public base URL'))).toBe(true)
  })

  it('validateSettingsDetailed maps threshold issues to the thresholds section with field keys', () => {
    const issues = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      thresholds: { ...DEFAULT_SETTINGS.thresholds, max_p99_latency_ms: -5, max_error_rate_pct: 150 },
    })
    const thresholdIssues = issues.filter(issue => issue.section === 'thresholds')
    expect(thresholdIssues.map(issue => issue.field)).toEqual(
      expect.arrayContaining(['thresholds.max_p99_latency_ms', 'thresholds.max_error_rate_pct']),
    )
    expect(settingsIssuesForField(issues, 'thresholds.max_p99_latency_ms')).toEqual([
      'Max P99 latency must be greater than 0 ms.',
    ])
    expect(settingsIssuesBySection(issues).thresholds?.length).toBe(2)
  })

  it('validateSettingsDetailed maps capacity and retention issues to capacity subsections', () => {
    const issues = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      capacity_planning: {
        ...DEFAULT_SETTINGS.capacity_planning,
        generator: { ...DEFAULT_SETTINGS.capacity_planning.generator, cpu_cores: 0 },
        availability: { source: 'configured', configured_available_generators: 0 },
      },
      archive_retention: { ...DEFAULT_SETTINGS.archive_retention, default_retention_days: 0, har_retention_days: 0 },
    })
    const capacityIssues = issues.filter(issue => issue.section === 'capacity')
    expect(capacityIssues.map(issue => issue.subsection)).toEqual(
      expect.arrayContaining(['generator', 'availability', 'retention']),
    )
    expect(capacityIssues.map(issue => issue.field)).toContain('archive_retention.har_retention_days')
  })

  it('accepts -1 (keep the files) but no other value below 1 for device evidence retention', () => {
    const field = 'archive_retention.device_evidence_retention_days'
    const refused = (days: number) => validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      archive_retention: { ...DEFAULT_SETTINGS.archive_retention, device_evidence_retention_days: days },
    }).some(issue => issue.field === field)
    expect([-2, -1, 0, 1, 1.5].map(refused)).toEqual([true, false, true, false, true])
  })

  it('validateSettings keeps the flat message list in sync with detailed issues', () => {
    const settings = {
      ...DEFAULT_SETTINGS,
      thresholds: { ...DEFAULT_SETTINGS.thresholds, max_p99_latency_ms: -5 },
    }
    expect(validateSettings(settings)).toEqual(validateSettingsDetailed(settings).map(issue => issue.message))
  })

  it('flags fleet saturated slots >= constrained slots', () => {
    const issues = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      thresholds: {
        ...DEFAULT_SETTINGS.thresholds,
        fleet_constrained_available_slots: 5,
        fleet_saturated_available_slots: 5,
      },
    })
    expect(settingsIssuesForField(issues, 'thresholds.fleet_saturated_available_slots')).toEqual([
      'Fleet saturated free slots must be less than fleet constrained free slots.',
    ])
  })

  it('flags cleared telemetry budgets and accepts explicit 0 as disabled', () => {
    const cleared = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      thresholds: { ...DEFAULT_SETTINGS.thresholds, max_telemetry_sample_age_ms: undefined },
    })
    expect(settingsIssuesForField(cleared, 'thresholds.max_telemetry_sample_age_ms')[0]).toContain('always enforced')

    const disabled = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      thresholds: { ...DEFAULT_SETTINGS.thresholds, max_telemetry_sample_age_ms: 0 },
    })
    expect(settingsIssuesForField(disabled, 'thresholds.max_telemetry_sample_age_ms')).toEqual([])

    const negative = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      thresholds: { ...DEFAULT_SETTINGS.thresholds, max_telemetry_sample_age_ms: -1 },
    })
    expect(settingsIssuesForField(negative, 'thresholds.max_telemetry_sample_age_ms')[0]).toContain('>= 0 ms')
  })

  it('validates the p99 stop sample count and its dependency on the p99 threshold', () => {
    const missingLevel = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      thresholds: { ...DEFAULT_SETTINGS.thresholds, p99_latency_stop_consecutive_samples: 3 },
    })
    expect(settingsIssuesForField(missingLevel, 'thresholds.p99_latency_stop_consecutive_samples')[0]).toContain('requires Max Response Time (P99)')

    const valid = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      thresholds: { ...DEFAULT_SETTINGS.thresholds, max_p99_latency_ms: 1500, p99_latency_stop_consecutive_samples: 3 },
    })
    expect(settingsIssuesForField(valid, 'thresholds.p99_latency_stop_consecutive_samples')).toEqual([])

    const fractional = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      thresholds: { ...DEFAULT_SETTINGS.thresholds, max_p99_latency_ms: 1500, p99_latency_stop_consecutive_samples: 2.5 },
    })
    expect(settingsIssuesForField(fractional, 'thresholds.p99_latency_stop_consecutive_samples')[0]).toContain('integer')
  })

  it('capacityDraftIssues flags blank drafts as required and non-numeric drafts as not numbers', () => {
    const issues = capacityDraftIssues({
      'capacity_planning.generator.memory_mb': '',
      'capacity_planning.availability.configured_available_generators': 'abc',
      'capacity_planning.reservations.1.reserved_generators': '',
      'capacity_planning.headroom_pct': '15',
      'general.max_concurrent_tests': '',
      'grafana.timeout_seconds': 'abc',
    })
    expect(issues.map(issue => issue.message)).toEqual(
      expect.arrayContaining([
        'Generator memory (MB) is required.',
        'Configured available generators must be a number.',
        'Reservation 2 reserved generators is required.',
        'Max concurrent tests is required.',
        'Grafana timeout (seconds) must be a number.',
      ]),
    )
    expect(issues.find(issue => issue.field === 'general.max_concurrent_tests')).toMatchObject({ section: 'general', subsection: 'platform' })
    expect(issues.find(issue => issue.field === 'grafana.timeout_seconds')).toMatchObject({ section: 'integrations', subsection: 'grafana' })
    expect(issues.some(issue => issue.field === 'capacity_planning.headroom_pct')).toBe(false)
  })

  it('reservationUsageSummary counts only always-active global reservations', () => {
    const summary = reservationUsageSummary({
      ...DEFAULT_SETTINGS,
      capacity_planning: {
        ...DEFAULT_SETTINGS.capacity_planning,
        availability: { source: 'configured', configured_available_generators: 6 },
        reservations: [
          { project_id: 'checkout', reserved_generators: 2 },
          { project_id: 'payments', reserved_generators: 3, pool_id: 'pool-1' },
          { project_id: 'reports', reserved_generators: 4, starts_at: '2026-08-01T00:00:00Z' },
          { project_id: '', reserved_generators: 5 },
          { project_id: 'batch', reserved_generators: 0 },
        ],
      },
    })
    expect(summary).toEqual({ reserved: 2, configured: 6, free: 4, overbooked: false })
  })

  it('validateSettingsDetailed flags global reservation overbooking', () => {
    const issues = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      capacity_planning: {
        ...DEFAULT_SETTINGS.capacity_planning,
        availability: { source: 'configured', configured_available_generators: 2 },
        reservations: [
          { project_id: 'checkout', reserved_generators: 2 },
          { project_id: 'payments', reserved_generators: 1 },
        ],
      },
    })
    expect(settingsIssuesForField(issues, 'capacity_planning.reservations')).toEqual([
      'Always-active global reservations (3) exceed configured available generators (2).',
    ])
  })

  it('validateSettingsDetailed requires a trusted-proxy gate for trusted_headers auth', () => {
    const trustedHeaders = {
      ...DEFAULT_SETTINGS,
      auth: {
        ...DEFAULT_SETTINGS.auth,
        mode: 'trusted_headers' as const,
        user_header: 'X-Forwarded-User',
        roles_header: 'X-Forwarded-Roles',
      },
    }
    // Mirrors enforceAuthPosture in pkg/api/server.go: neither gate configured
    // means the controller refuses to start under APEXLOAD_ENV=production.
    const ungated = validateSettingsDetailed(trustedHeaders)
    expect(settingsIssuesForField(ungated, 'auth.trusted_proxy_cidrs')[0]).toContain('trusted proxy CIDR allowlist')

    const blankCIDRs = validateSettingsDetailed({
      ...trustedHeaders,
      auth: { ...trustedHeaders.auth, trusted_proxy_cidrs: ['  '] },
    })
    expect(settingsIssuesForField(blankCIDRs, 'auth.trusted_proxy_cidrs').length).toBe(1)

    const withCIDR = validateSettingsDetailed({
      ...trustedHeaders,
      auth: { ...trustedHeaders.auth, trusted_proxy_cidrs: ['10.0.0.0/8'] },
    })
    expect(settingsIssuesForField(withCIDR, 'auth.trusted_proxy_cidrs')).toEqual([])

    const withSecret = validateSettingsDetailed({
      ...trustedHeaders,
      auth: { ...trustedHeaders.auth, trusted_proxy_secret_env_var: 'APEXLOAD_TRUSTED_PROXY_SECRET' },
    })
    expect(settingsIssuesForField(withSecret, 'auth.trusted_proxy_cidrs')).toEqual([])

    // Other modes must stay unaffected.
    expect(settingsIssuesForField(validateSettingsDetailed(DEFAULT_SETTINGS), 'auth.trusted_proxy_cidrs')).toEqual([])
  })

  it('accepts Local Test Login without OIDC or trusted-header fields', () => {
    const local = {
      ...DEFAULT_SETTINGS,
      auth: { ...DEFAULT_SETTINGS.auth, mode: 'local' as const },
    }
    expect(settingsIssuesForField(validateSettingsDetailed(local), 'auth.mode')).toEqual([])
    expect(validateSettings(local).some(issue => issue.includes('OIDC'))).toBe(false)
  })

  it('grandfathers a saved ungated trusted_headers posture so unrelated settings stay saveable', () => {
    const trustedHeaders = {
      ...DEFAULT_SETTINGS,
      auth: {
        ...DEFAULT_SETTINGS.auth,
        mode: 'trusted_headers' as const,
        user_header: 'X-Forwarded-User',
        roles_header: 'X-Forwarded-Roles',
      },
    }
    // Switching to trusted_headers without a gate is still refused: the saved
    // posture is dev, so the controller may well be running in production.
    expect(settingsIssuesForField(validateSettingsDetailed(trustedHeaders), 'auth.trusted_proxy_cidrs').length).toBe(1)

    // A controller that serves an ungated trusted_headers posture proves it is
    // not in production (enforceAuthPosture would have refused to boot), so the
    // page-global save block must not strand it on unrelated settings.
    normalizeDashboardSystemSettings(trustedHeaders)
    expect(settingsIssuesForField(validateSettingsDetailed(trustedHeaders), 'auth.trusted_proxy_cidrs')).toEqual([])

    // Clearing a gate that the server does have stays blocked.
    normalizeDashboardSystemSettings({
      ...trustedHeaders,
      auth: { ...trustedHeaders.auth, trusted_proxy_cidrs: ['10.0.0.0/8'] },
    })
    expect(settingsIssuesForField(validateSettingsDetailed(trustedHeaders), 'auth.trusted_proxy_cidrs').length).toBe(1)

    // So does introducing trusted_headers from any non-trusted-headers posture.
    normalizeDashboardSystemSettings(DEFAULT_SETTINGS)
    expect(settingsIssuesForField(validateSettingsDetailed(trustedHeaders), 'auth.trusted_proxy_cidrs').length).toBe(1)
  })

  it('trustedProxyGateConfigured mirrors the Go helper trim semantics', () => {
    expect(trustedProxyGateConfigured(DEFAULT_SETTINGS.auth)).toBe(false)
    expect(trustedProxyGateConfigured({ ...DEFAULT_SETTINGS.auth, trusted_proxy_cidrs: ['  ', ''] })).toBe(false)
    expect(trustedProxyGateConfigured({ ...DEFAULT_SETTINGS.auth, trusted_proxy_cidrs: ['  ', ' 10.0.0.0/8 '] })).toBe(true)
    expect(trustedProxyGateConfigured({ ...DEFAULT_SETTINGS.auth, trusted_proxy_secret_env_var: '   ' })).toBe(false)
    expect(trustedProxyGateConfigured({ ...DEFAULT_SETTINGS.auth, trusted_proxy_secret_env_var: 'APEXLOAD_TRUSTED_PROXY_SECRET' })).toBe(true)
  })

  it('reservationPoolIssues flags unknown pools and skips when the pool list is unavailable', () => {
    const reservations = [
      { project_id: 'checkout', reserved_generators: 1, pool_id: 'pool-known' },
      { project_id: 'payments', reserved_generators: 1, pool_id: 'pool-missing' },
      { project_id: 'reports', reserved_generators: 1 },
    ]
    const pools = [{ id: 'pool-known', name: 'Known', cloud_provider: 'aws', status: 'active', created_at: '2026-07-01T00:00:00Z', updated_at: '2026-07-01T00:00:00Z' }]
    const issues = reservationPoolIssues(reservations, pools)
    expect(issues).toEqual([
      expect.objectContaining({
        field: 'capacity_planning.reservations.1.pool_id',
        message: 'Reservation 2 references an unknown fleet pool.',
      }),
    ])
    expect(reservationPoolIssues(reservations, null)).toEqual([])
  })

  it('describeSettingsSaveError maps 409 conflicts and reservation rejections to actionable guidance', () => {
    const conflict = describeSettingsSaveError(409, 'system settings changed concurrently; refresh and retry')
    expect(conflict.offerReload).toBe(true)
    expect(conflict.message).toContain('Reload settings')
    expect(describeSettingsSaveError(412, 'precondition failed').offerReload).toBe(true)
    expect(describeSettingsSaveError(428, 'precondition required').offerReload).toBe(true)

    const overbooked = describeSettingsSaveError(400, 'capacity_planning.reservations cannot exceed configured available generators')
    expect(overbooked.focusSection).toBe('capacity')
    expect(overbooked.focusCapacitySubsection).toBe('reservations')

    const unknownPool = describeSettingsSaveError(400, 'capacity_planning.reservations references unknown fleet pool "pool-x"')
    expect(unknownPool.focusCapacitySubsection).toBe('reservations')

    const fence = describeSettingsSaveError(400, 'capacity_planning update rejected: approved timeslot demand exceeds envelope')
    expect(fence.focusCapacitySubsection).toBe('reservations')
    expect(fence.message).toContain('Approved capacity timeslots')

    const passthrough = describeSettingsSaveError(400, 'general.api_endpoint is required')
    expect(passthrough).toEqual({ message: 'general.api_endpoint is required' })
  })

  it('excludes resource and shared-assets destinations from validation issue badges', () => {
    const issues = [{ section: 'capacity' as const, subsection: 'retention', field: 'archive_retention.default_retention_days', message: 'Invalid days' }]
    expect(settingsIssuesForDestination(issues, { section: 'capacity', subsection: 'retention' })).toHaveLength(1)
    expect(settingsIssuesForDestination(issues, { section: 'capacity', resource: 'pools' })).toEqual([])
    expect(settingsIssuesForDestination(issues, { section: 'capacity', sharedAssets: 'secrets' })).toEqual([])
  })

  it('normalizes empty write-only api_token drafts so Clear Entry returns to saved webhook equality', () => {
    const normalized = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      notifications: {
        webhooks: [{ name: 'Dynatrace', format: 'dynatrace' as const, url: 'https://dt.example/events', enabled: true, has_api_token: true, events: [] }],
      },
    })
    const saved = normalized.notifications.webhooks[0]
    expect(saved.api_token).toBe('')
    const edited = updateNotificationWebhookDraft(saved, { api_token: 'dt0c01.secret', has_api_token: true })
    expect(edited.api_token).toBe('dt0c01.secret')
    const cleared = updateNotificationWebhookDraft(edited, { api_token: '' })
    expect(cleared).toEqual(saved)
  })

  it('normalizes and validates ai_agent settings', () => {
    const missing = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      ai_agent: undefined,
    })
    expect(missing.ai_agent).toMatchObject({
      enabled: false,
      provider: 'openai_compatible',
      base_url: 'https://api.openai.com/v1',
      timeout_seconds: 30,
      max_tokens: 2048,
    })

    const invalid = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      ai_agent: {
        enabled: true,
        provider: 'openai_compatible',
        base_url: 'ftp://user:pass@llm.example.test/v1?x=1',
        model: '',
        api_key_env_var: 'NOT_APEXLOAD_PREFIX',
        timeout_seconds: 200,
        max_tokens: 12,
        temperature: 2.5,
      },
    })
    expect(invalid.map(i => i.field)).toEqual(expect.arrayContaining([
      'ai_agent.base_url',
      'ai_agent.timeout_seconds',
      'ai_agent.max_tokens',
      'ai_agent.temperature',
      'ai_agent.api_key_env_var',
      'ai_agent.model',
    ]))

    const valid = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      ai_agent: {
        enabled: true,
        provider: 'openai_compatible',
        base_url: 'https://llm.example.test/v1',
        model: 'gpt-4o-mini',
        api_key_env_var: 'APEXLOAD_AI_KEY',
        timeout_seconds: 45,
        max_tokens: 2048,
        temperature: 0,
      },
    })
    expect(valid).toEqual([])

    const anthropicNormalized = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      ai_agent: { enabled: true, provider: 'anthropic', base_url: '', model: 'claude-sonnet-4-5' },
    })
    expect(anthropicNormalized.ai_agent?.base_url).toBe('https://api.anthropic.com/v1')

    const anthropicTooHot = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      ai_agent: {
        enabled: true,
        provider: 'anthropic',
        base_url: 'https://api.anthropic.com/v1',
        model: 'claude-sonnet-4-5',
        temperature: 1.4,
      },
    })
    expect(anthropicTooHot.map(i => i.field)).toContain('ai_agent.temperature')

    const geminiOK = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      ai_agent: {
        enabled: true,
        provider: 'gemini',
        base_url: 'https://generativelanguage.googleapis.com/v1beta',
        model: 'gemini-2.5-flash',
        temperature: 1.4,
      },
    })
    expect(geminiOK).toEqual([])
  })

  it('shiftIndexedRecordOnRemove drops the removed row and shifts higher indices down by one', () => {
    const initial = {
      'general.max_concurrent_tests': '10',
      'capacity_planning.reservations': 'overbooked',
      'capacity_planning.reservations.bad.field': 'keep',
      'capacity_planning.reservations.0.reserved_generators': '',
      'capacity_planning.reservations.1.reserved_generators': 'abc',
      'capacity_planning.reservations.2.reserved_generators': '7',
    }
    expect(shiftIndexedRecordOnRemove(initial, 'capacity_planning.reservations.', 1)).toEqual({
      'general.max_concurrent_tests': '10',
      'capacity_planning.reservations': 'overbooked',
      'capacity_planning.reservations.bad.field': 'keep',
      'capacity_planning.reservations.0.reserved_generators': '',
      'capacity_planning.reservations.1.reserved_generators': '7',
    })

    expect(shiftIndexedRecordOnRemove(
      { 'notifications.webhooks.0.url': true, 'notifications.webhooks.1.api_token': true },
      'notifications.webhooks.',
      0,
    )).toEqual({ 'notifications.webhooks.0.api_token': true })

    const untouched = { 'general.max_concurrent_tests': true }
    expect(shiftIndexedRecordOnRemove(untouched, 'thresholds.phase_latency.', 0)).toBe(untouched)
  })

  it('normalizes and validates redacted webhook URLs safely across viewer and admin edits', () => {
    expect(containsRedactedWebhookUrlPlaceholder('https://hooks.slack.com/[redacted]')).toBe(true)
    expect(containsRedactedWebhookUrlPlaceholder('https://hooks.slack.com/%5BREDACTED%5D')).toBe(true)
    expect(containsRedactedWebhookUrlPlaceholder('https://hooks.slack.com/[redacted-url]')).toBe(true)
    expect(containsRedactedWebhookUrlPlaceholder('https://hooks.slack.com/%5Bredacted]/100%')).toBe(true)
    expect(containsRedactedWebhookUrlPlaceholder('https://hooks.slack.com/services/T1/B2/token')).toBe(false)

    const normalized = normalizeDashboardSystemSettings({
      ...DEFAULT_SETTINGS,
      notifications: {
        webhooks: [
          { name: 'Masked', enabled: true, url: 'https://outlook.office.com/[redacted]', url_redacted: true, format: 'teams', events: [] },
          { name: 'MaskedHostless', enabled: true, url: '[redacted-url]', url_redacted: true, format: 'slack', events: [] },
          { name: 'Visible', enabled: true, url: 'https://hooks.slack.com/services/T1/B2/secret', url_redacted: false, format: 'slack', events: [] },
        ],
      },
    })
    expect(normalized.notifications.webhooks[0].url_redacted).toBe(true)
    expect(normalized.notifications.webhooks[1].url_redacted).toBe(true)
    expect('url_redacted' in normalized.notifications.webhooks[2]).toBe(false)

    // Masked URL from non-admin GET (including host-less `[redacted-url]` fallback) must not raise validation errors.
    expect(validateSettingsDetailed(normalized).filter(i => i.field?.startsWith('notifications.webhooks.'))).toEqual([])

    // Editing a webhook name keeps url_redacted, whereas changing URL clears url_redacted so placeholders are rejected.
    const maskedHook = normalized.notifications.webhooks[0]
    expect(updateNotificationWebhookDraft(maskedHook, { name: 'Renamed' }).url_redacted).toBe(true)
    const editedUrl = updateNotificationWebhookDraft(maskedHook, { url: 'https://outlook.office.com/%5Bredacted%5D' })
    expect(editedUrl.url_redacted).toBeUndefined()

    const invalidIssues = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      notifications: {
        webhooks: [
          { name: 'Literal', enabled: true, url: 'https://hooks.slack.com/[redacted]', format: 'slack', events: [] },
          { name: 'Encoded', enabled: true, url: 'https://hooks.slack.com/%5Bredacted%5D', format: 'slack', events: [] },
          { name: 'MixedStrayPercent', enabled: true, url: 'https://hooks.slack.com/%5Bredacted]/100%', format: 'slack', events: [] },
          { name: 'HostFallback', enabled: true, url: 'https://hooks.slack.com/[redacted-url]', format: 'slack', events: [] },
        ],
      },
    })
    expect(invalidIssues.filter(i => i.field?.startsWith('notifications.webhooks.'))).toHaveLength(4)
    expect(invalidIssues[0].message).toContain('redacted placeholder')
  })

  it('validates Entra Graph sync interval to allow 0 or integers between 300 and 7200', () => {
    const entraBase = {
      ...DEFAULT_SETTINGS,
      auth: {
        ...DEFAULT_SETTINGS.auth,
        mode: 'oidc' as const,
        provider: 'entra' as const,
        entra_tenant_id: '11111111-1111-1111-1111-111111111111',
        client_id: '22222222-2222-2222-2222-222222222222',
        redirect_url: 'https://apex.example.com/api/v1/auth/callback',
        logout_url: 'https://apex.example.com/?signed_out=1',
      },
    }

    for (const validInterval of [0, 300, 1800, 7200]) {
      const issues = validateSettingsDetailed({
        ...entraBase,
        auth: { ...entraBase.auth, graph_sync_interval_seconds: validInterval },
      })
      expect(issues.filter(i => i.field === 'auth.graph_sync_interval_seconds')).toEqual([])
    }

    for (const invalidInterval of [-1, 100, 299, 300.5, 7201]) {
      const issues = validateSettingsDetailed({
        ...entraBase,
        auth: { ...entraBase.auth, graph_sync_interval_seconds: invalidInterval },
      })
      expect(issues.filter(i => i.field === 'auth.graph_sync_interval_seconds')).toHaveLength(1)
    }
  })

  it('matches Go backend rules for Confluence allowed hosts, private CIDRs, and CA file path', () => {
    const valid = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      confluence: {
        ...DEFAULT_SETTINGS.confluence!,
        allowed_hosts: ['wiki.corp.internal:8443'],
        approved_private_cidrs: [
          'fc00::/8',
          'fd00:0ec2:0001:0000:0000:0000:0000:0000/48',
          '::ffff:10.20.0.0/112',
          '10.20.0.0/16',
        ],
        ca_cert_file: '/etc/ssl/certs/confluence-ca.pem',
      },
    })
    expect(valid.filter(i => i.field?.startsWith('confluence.'))).toEqual([])

    for (const badCIDR of [
      'fc00::/7',
      'fd01::/9',
      'fd00:ec2:0:0:0:0:0:254/128',
      'fd12:::::/48',
      '10.01.0.0/16',
      '10.20.0.0/08',
    ]) {
      const issues = validateSettingsDetailed({
        ...DEFAULT_SETTINGS,
        confluence: {
          ...DEFAULT_SETTINGS.confluence!,
          approved_private_cidrs: [badCIDR],
        },
      })
      expect(settingsIssuesForField(issues, 'confluence.approved_private_cidrs')).toHaveLength(1)
    }

    const badBracket = validateSettingsDetailed({
      ...DEFAULT_SETTINGS,
      confluence: {
        ...DEFAULT_SETTINGS.confluence!,
        allowed_hosts: ['[wiki.corp.internal]:8443'],
        ca_cert_file: '/etc/ssl/../shadow',
      },
    })
    expect(settingsIssuesForField(badBracket, 'confluence.allowed_hosts')).toHaveLength(1)
    expect(settingsIssuesForField(badBracket, 'confluence.ca_cert_file')).toHaveLength(1)
  })
})
