import { useCallback, useEffect, useState } from 'react'
import { helpArticles, type HelpArticle } from '../helpContent'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import { WORKSPACE_SCOPE_PARAMS } from './helpRouteKey'

export const HELP_RIGHT_RAIL_COLLAPSED_KEY = 'apexload.help.rightRailCollapsed'
export const HELP_RIGHT_RAIL_TAB_KEY = 'apexload.help.rightRailTab'

function readHelpDesktopWide(): boolean {
  if (typeof window === 'undefined') return false
  if (typeof window.matchMedia === 'function') {
    return window.matchMedia('(min-width: 1321px)').matches
  }
  return window.innerWidth >= 1321
}

/** Shared collapsed state and wide-desktop breakpoint tracker for HelpRightRail. */
export function useHelpRightRailState() {
  const [collapsed, setCollapsed] = useState(
    () => readStoredString(HELP_RIGHT_RAIL_COLLAPSED_KEY) === 'true',
  )
  const [isDesktopWide, setIsDesktopWide] = useState(readHelpDesktopWide)

  const toggleCollapsed = useCallback(() => {
    setCollapsed(previous => {
      const next = !previous
      writeStoredString(HELP_RIGHT_RAIL_COLLAPSED_KEY, String(next))
      return next
    })
  }, [])

  useEffect(() => {
    if (typeof window === 'undefined') return
    const update = () => setIsDesktopWide(readHelpDesktopWide())
    update()
    window.addEventListener('resize', update, { passive: true })
    const media = typeof window.matchMedia === 'function' ? window.matchMedia('(min-width: 1321px)') : null
    media?.addEventListener?.('change', update)
    return () => {
      window.removeEventListener('resize', update)
      media?.removeEventListener?.('change', update)
    }
  }, [])

  return { collapsed, toggleCollapsed, isDesktopWide }
}

export type HelpRelatedSettingsAccess = 'workspace' | 'system' | 'security-policy' | 'access-workspace' | 'admin-guide'

export interface HelpRelatedLink {
  label: string
  href: string
  description: string
  settingsAccess?: HelpRelatedSettingsAccess
}

export interface HelpRelatedLinkAccess {
  canOpenSettings?: boolean
  canManageSystem?: boolean
  canAccessSecurityPolicies?: boolean
  canUseAccessWorkspace?: boolean
}

const ARTICLE_APP_LINKS: Record<string, HelpRelatedLink[]> = {
  'first-test': [
    { label: 'Scenarios', href: '#/tests', description: 'Create and run load scenarios' },
    { label: 'Scripts', href: '#/scripts', description: 'Author or import request scripts' },
    { label: 'Results', href: '#/results', description: 'Inspect completed run reports' },
  ],
  orientation: [
    { label: 'Dashboard', href: '#/dashboard', description: 'Project readiness and active runs' },
    { label: 'Scenarios', href: '#/tests', description: 'Browse scenarios and execution plans' },
  ],
  authoring: [
    { label: 'Scripts', href: '#/scripts', description: 'Open the script library and builder' },
    { label: 'Scenarios', href: '#/tests', description: 'Attach scripts to scenarios' },
  ],
  'ai-workflows': [
    { label: 'Scripts', href: '#/scripts', description: 'Use AI-assisted authoring inside Scripts' },
    { label: 'AI agent', href: '#/settings?setting=ai-agent', description: 'Configure optional runtime settings Q&A guidance', settingsAccess: 'system' },
  ],
  dsl: [
    { label: 'Scripts', href: '#/scripts', description: 'Edit scripts with DSL validation' },
    { label: 'Scenarios', href: '#/tests', description: 'Configure workloads around authored scripts' },
  ],
  'dsl-operator-guide': [
    { label: 'Scripts', href: '#/scripts', description: 'Try the DSL in the script builder' },
  ],
  runtime: [
    { label: 'Scripts', href: '#/scripts', description: 'Inspect script-level runtime settings' },
    { label: 'Scenarios', href: '#/tests', description: 'Override runtime settings per scenario group' },
  ],
  replay: [
    { label: 'Scripts', href: '#/scripts?mode=record', description: 'Launch recording and replay tools' },
  ],
  debugger: [
    { label: 'Scripts', href: '#/scripts', description: 'Replay and debug individual scripts' },
  ],
  'recording-agent': [
    { label: 'Scripts', href: '#/scripts?mode=record', description: 'Connect a local browser recording session' },
  ],
  'recording-profiles': [
    { label: 'Scripts', href: '#/scripts?mode=record', description: 'Apply a recording profile during capture' },
  ],
  imports: [
    { label: 'Import scripts', href: '#/scripts?mode=import', description: 'Import OpenAPI, HAR, JMeter, k6, or LoadRunner archives' },
    { label: 'Import credential policy', href: '#/access?setting=imports', description: 'Review imported secret handling rules', settingsAccess: 'security-policy' },
  ],
  'import-fidelity': [
    { label: 'Import scripts', href: '#/scripts?mode=import', description: 'Run guided import repair workflows' },
  ],
  data: [
    { label: 'Shared assets', href: '#/shared-assets', description: 'Manage shared data pools and project secrets' },
  ],
  'shared-assets': [
    { label: 'Shared assets', href: '#/shared-assets', description: 'Open data pools, secrets, and files' },
    { label: 'Settings', href: '#/settings', description: 'Open workspace and deployment settings', settingsAccess: 'workspace' },
  ],
  'live-data-tables': [
    { label: 'Project live tables', href: '#/shared-assets?section=test-data&kind=live', description: 'Inspect shared runtime queues and tables' },
  ],
  'project-live-tables': [
    { label: 'Project live tables', href: '#/shared-assets?section=test-data&kind=live', description: 'Manage project-scoped live tables' },
  ],
  'native-script-data-services': [
    { label: 'Project live tables', href: '#/shared-assets?section=test-data&kind=live', description: 'Inspect native queue and table backing stores' },
  ],
  'distributed-rendezvous': [
    { label: 'Scenarios', href: '#/tests', description: 'Review scenario group coordination settings' },
  ],
  scenarios: [
    { label: 'Scenarios', href: '#/tests', description: 'Configure workloads and SLA policies' },
    { label: 'Execution plans', href: '#/tests?view=plans', description: 'Chain scenarios into multi-stage plans' },
  ],
  'authoring-scenario-fidelity': [
    { label: 'Scenarios', href: '#/tests', description: 'Review scenario validation and run contracts' },
  ],
  execution: [
    { label: 'Monitoring', href: '#/monitoring', description: 'Track live fleet, run telemetry, and schedules' },
    { label: 'Scenarios', href: '#/tests', description: 'Start a test from a saved scenario' },
  ],
  results: [
    { label: 'Results', href: '#/results', description: 'Open run archives and comparison reports' },
  ],
  'native-analytics': [
    { label: 'Results', href: '#/results', description: 'Inspect percentile and throughput reports' },
  ],
  'root-cause': [
    { label: 'Results', href: '#/results', description: 'Inspect Diagnostics in completed runs' },
    { label: 'Project analysis', href: '#/settings?setting=analysis', description: 'Configure project root-cause settings', settingsAccess: 'workspace' },
  ],
  'browser-intelligence': [
    { label: 'Results', href: '#/results', description: 'Inspect browser waterfalls and journey metrics' },
    { label: 'Browser & journey policies', href: '#/settings?setting=analysis-policies', description: 'Configure browser intelligence guardrails', settingsAccess: 'workspace' },
  ],
  prometheus: [
    { label: 'Prometheus test monitoring', href: '#/settings?setting=prometheus-capture', description: 'Configure target PromQL capture', settingsAccess: 'workspace' },
    { label: 'Monitoring telemetry', href: '#/monitoring?category=telemetry', description: 'Inspect controller and target telemetry' },
  ],
  'prometheus-monitoring': [
    { label: 'Prometheus test monitoring', href: '#/settings?setting=prometheus-capture', description: 'Configure target PromQL capture', settingsAccess: 'workspace' },
    { label: 'Monitoring telemetry', href: '#/monitoring?category=telemetry', description: 'Check live telemetry health' },
  ],
  dynatrace: [
    { label: 'Dynatrace test capture', href: '#/settings?setting=dynatrace-capture', description: 'Configure Dynatrace event webhooks and capture', settingsAccess: 'workspace' },
    { label: 'Monitoring telemetry', href: '#/monitoring?category=telemetry', description: 'Review webhook and telemetry status' },
  ],
  'dynatrace-monitoring': [
    { label: 'Dynatrace test capture', href: '#/settings?setting=dynatrace-capture', description: 'Configure Dynatrace connections and monitors', settingsAccess: 'workspace' },
  ],
  'elastic-monitoring': [
    { label: 'Elastic test capture', href: '#/settings?setting=elk-capture', description: 'Configure Elasticsearch or OpenSearch capture', settingsAccess: 'workspace' },
    { label: 'Monitoring telemetry', href: '#/monitoring?category=telemetry', description: 'Review collector diagnostics' },
  ],
  powerbi: [
    { label: 'Power BI', href: '#/settings?setting=powerbi', description: 'Configure Power BI export integration', settingsAccess: 'system' },
  ],
  'monitoring-governance': [
    { label: 'Monitoring telemetry', href: '#/monitoring?category=telemetry', description: 'Inspect active telemetry diagnostics and alerts' },
  ],
  'object-activity': [
    { label: 'Activity', href: '#/activity', description: 'Review archived object activity logs' },
  ],
  github: [
    { label: 'GitHub', href: '#/settings?setting=github', description: 'Configure GitHub sync connection', settingsAccess: 'system' },
    { label: 'Project GitHub policy', href: '#/settings?setting=github-policy', description: 'Review project repository policies', settingsAccess: 'workspace' },
  ],
  'api-overview': [
    { label: 'API Reference (OpenAPI)', href: '#/swagger', description: 'Search live controller REST endpoints' },
  ],
  authentication: [
    { label: 'API Reference (OpenAPI)', href: '#/swagger', description: 'Inspect endpoint access requirements' },
    { label: 'Access', href: '#/access', description: 'Manage service accounts and role bindings', settingsAccess: 'access-workspace' },
  ],
  'api-workflows': [
    { label: 'API Reference (OpenAPI)', href: '#/swagger', description: 'Browse request schemas and examples' },
  ],
  cli: [
    { label: 'API Reference (OpenAPI)', href: '#/swagger', description: 'View endpoints backed by apexctl commands' },
  ],
  ci: [
    { label: 'API Reference (OpenAPI)', href: '#/swagger', description: 'Inspect CI run trigger and report APIs' },
  ],
  mcp: [
    { label: 'API Reference (OpenAPI)', href: '#/swagger', description: 'Explore full toolset REST routes' },
  ],
  administration: [
    { label: 'Access', href: '#/access', description: 'Manage users, roles, service accounts, and audit logs', settingsAccess: 'access-workspace' },
    { label: 'Settings', href: '#/settings', description: 'Configure deployment and infrastructure settings', settingsAccess: 'system' },
  ],
  identity: [
    { label: 'Authentication', href: '#/access?setting=authentication', description: 'Configure OIDC and local authentication policy', settingsAccess: 'security-policy' },
    { label: 'Access', href: '#/access', description: 'Review user role bindings and audit events', settingsAccess: 'access-workspace' },
  ],
  clusters: [
    { label: 'Kubernetes clusters', href: '#/settings?setting=clusters', description: 'Manage registered generator clusters', settingsAccess: 'system' },
  ],
  'data-model': [
    { label: 'Database browser', href: '#/settings?setting=database', description: 'Inspect read-only entity tables', settingsAccess: 'system' },
  ],
  operations: [
    { label: 'Controller & runtime', href: '#/settings?setting=platform', description: 'Inspect platform settings', settingsAccess: 'system' },
    { label: 'Archive & HAR retention', href: '#/settings?setting=retention', description: 'Review retention policies', settingsAccess: 'system' },
  ],
  capabilities: [
    { label: 'CloudTest parity ledger', href: '#/docs?guide=admin-guide&article=administration', description: 'Inspect live CloudTest compatibility ledger in Administration', settingsAccess: 'admin-guide' },
  ],
  support: [
    { label: 'Admin support channel', href: '#/settings?setting=admin-support', description: 'Configure Microsoft Teams support channel and triage inbox', settingsAccess: 'system' },
  ],
}

const IMPORT_ARTICLE_IDS = new Set(['lr-web', 'lr-java', 'lr-truclient', 'lr-java-vuser'])
const UTILITY_ARTICLE_IDS = new Set(['capabilities', 'changes', 'support'])

function scopedHref(baseHash: string, currentHash: string): string {
  const queryIndex = currentHash.indexOf('?')
  if (queryIndex < 0) return baseHash
  const currentParams = new URLSearchParams(currentHash.slice(queryIndex + 1))
  const scopeEntries: [string, string][] = []
  for (const key of WORKSPACE_SCOPE_PARAMS) {
    const value = currentParams.get(key)
    if (value) scopeEntries.push([key, value])
  }
  if (scopeEntries.length === 0) return baseHash
  const [path, existingQuery = ''] = baseHash.split('?')
  const params = new URLSearchParams(existingQuery)
  for (const [key, value] of scopeEntries) params.set(key, value)
  return `${path}?${params}`
}

/** Returns role-gated in-app links related to a Help article while carrying active workspace scope. */
export function getRelatedAppLinks(
  articleId: string,
  isAdmin: boolean,
  currentHash: string,
  access?: HelpRelatedLinkAccess,
): HelpRelatedLink[] {
  const canOpenSettings = access?.canOpenSettings ?? isAdmin
  const canManageSystem = access?.canManageSystem ?? isAdmin
  const canAccessSecurityPolicies = access?.canAccessSecurityPolicies ?? isAdmin
  const canUseAccessWorkspace = access?.canUseAccessWorkspace ?? isAdmin
  const candidates = IMPORT_ARTICLE_IDS.has(articleId)
    ? ARTICLE_APP_LINKS['import-fidelity']
    : Object.prototype.hasOwnProperty.call(ARTICLE_APP_LINKS, articleId)
      ? ARTICLE_APP_LINKS[articleId]
      : []
  return candidates
    .filter(link => {
      switch (link.settingsAccess) {
        case 'system':
          return canManageSystem
        case 'workspace':
          return canOpenSettings
        case 'security-policy':
          return canAccessSecurityPolicies
        case 'access-workspace':
          return canUseAccessWorkspace
        case 'admin-guide':
          return isAdmin
        default:
          return true
      }
    })
    .map(link => ({ ...link, href: scopedHref(link.href, currentHash) }))
}

/** Returns up to 5 sibling articles sharing the current article's area and catalog group. */
export function getSiblingArticles(article: HelpArticle, isAdmin: boolean): HelpArticle[] {
  const targetGroup = article.group || ''
  return helpArticles
    .filter(candidate =>
      candidate.id !== article.id
      && !UTILITY_ARTICLE_IDS.has(candidate.id)
      && candidate.area === article.area
      && (candidate.group || '') === targetGroup
      && (isAdmin || candidate.area !== 'admin-guide'),
    )
    .slice(0, 5)
}
