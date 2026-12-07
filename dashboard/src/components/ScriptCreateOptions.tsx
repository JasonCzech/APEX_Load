import TabList from './ux/TabList'
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { type AuthoringComponent, type AuthoringTemplate, type StoredScript } from '../types'
import { type AuthoringImportSurface } from '../types/scriptImports'
import { type ScriptDefinition } from '../types/scripts'
import { useApi } from '../hooks/useApi'
import { useHasTopbarContributionProvider } from '../hooks/TopbarContributionProvider'
import PageViewToggle from './PageViewToggle'
import WorkspaceCompanionRail, { type WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'
import { useWorkspaceCompanionRailState, useWorkspaceHelpSelection, type WorkspaceHelpTopicTarget } from './ux/workspaceCompanionRailState'
import { resolveScriptBuilderHelpTopic } from './scriptBuilderHelpCatalog'
import { resolveImportGuide } from './importGuides'
import { HealthCountBadge, ObjectInfoBadge, ScriptHealthBadge } from './LibraryRowBadges'
import { authoringHealthCounts, prioritizeHealthInputs } from './authoringHealthInputs'
import { SortIndicator } from './SortIndicator'
import './ImportWorkflowGuide.css'
import './ux/WorkspaceDataTable.css'

interface Props {
  projectId?: string
  policyRefreshSignal?: number
  onBack: () => void
  onStartApiScript: () => void
  onStartSoapScript: () => void
  onStartJavaHttpScript: () => void
  onStartWebSocketScript: () => void
  onStartGrpcScript: () => void
  onStartDatabaseScript: () => void
  onStartNetworkScript: () => void
  onStartWebScript: () => void
  onOpenRecorder: () => void
  onStartJmsScript: () => void
  onStartKafkaScript: () => void
  onStartTemplateScript: (script: ScriptDefinition) => void
  onComposeComponent: (component: AuthoringComponent) => void
  onOpenImportSurface: (launcher: string, mode?: string | null) => void
  scripts?: StoredScript[]
  onStartExistingScript?: (script: StoredScript, options?: { migrateSecrets?: boolean }) => void
  canMigrateSecrets?: boolean
  workflow?: CreateWorkflow
  onWorkflowChange?: (workflow: CreateWorkflow) => void
  /** The Start new tab; held by the caller so it survives a draft opened and closed. */
  category?: StartNewCategory
  onCategoryChange?: (category: StartNewCategory) => void
}

type ExistingScriptSortKey = 'name' | 'health' | 'usage' | 'associated_releases' | 'created_at' | 'last_run'
type ExistingScriptSortDirection = 'asc' | 'desc'
export type StartNewCategory = 'templates' | 'editors' | 'blocks'
export type CreateWorkflow = 'existing' | 'start-new' | 'source'

function formatScriptStatus(status?: string) {
  return status ? status.replace(/_/g, ' ') : 'not scored'
}

function formatShortDate(value?: string) {
  if (!value) return 'Never'
  const timestamp = Date.parse(value)
  if (Number.isNaN(timestamp)) return 'Never'
  return new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', year: 'numeric' }).format(new Date(timestamp))
}

function getScriptReleaseNames(script: StoredScript) {
  const releases = [
    ...(script.associated_releases || []),
    ...(script.scenario_run_releases || []),
  ]
  return Array.from(new Set(releases.map(release => release.name).filter(Boolean)))
}

function releaseList(script: StoredScript) {
  return (script.associated_releases || []).map(release => release.name).join(', ')
}

function scenarioRunReleaseList(script: StoredScript) {
  return (script.scenario_run_releases || []).map(release => release.name).join(', ')
}

function formatScenarioCount(script: StoredScript) {
  const count = script.scenario_count || 0
  return `${count} scenario${count === 1 ? '' : 's'}`
}

function defaultImportMode(surface: AuthoringImportSurface): string | null {
  return surface.modes?.find(mode => mode.default)?.id || surface.modes?.[0]?.id || null
}

// Best-effort fallback used only when the controller capabilities response omits
// `import_surfaces` (older controllers) or the fetch fails. It MUST stay in sync with the
// backend authoringImportSurfaces() registry; the launcher set is pinned by
// ScriptCreateOptions.fallback.test.ts (and the backend by TestAuthoringCapabilitiesEndpoint)
// so drift fails a test rather than silently shipping a stale offline card list.
export const defaultImportSurfaces: AuthoringImportSurface[] = [
  {
    id: 'openapi',
    title: 'OpenAPI / Swagger',
    description: 'Generate grouped REST request flows with detected auth schemes, examples, variables, and candidate data pools.',
    badge: 'OAS',
    category: 'Contracts & collections',
    order: 10,
    launcher: 'openapi',
    visible: true,
  },
  {
    id: 'bruno',
    title: 'Bruno Collection',
    description: 'Convert Bruno HTTP requests into native APEX scripts, with source retention and review of unsupported behavior.',
    badge: 'BRU',
    category: 'Contracts & collections',
    order: 15,
    launcher: 'bruno',
    visible: true,
    protocols: ['HTTP', 'REST', 'SOAP'],
  },
  {
    id: 'postman',
    title: 'Postman Collection',
    description: 'Convert collection folders, requests, variables, and auth placeholders into a reviewable HTTP script.',
    badge: 'PM',
    category: 'Contracts & collections',
    order: 20,
    launcher: 'postman',
    visible: true,
    protocols: ['HTTP', 'REST', 'SOAP'],
  },
  {
    id: 'wsdl',
    title: 'WSDL / SOAP',
    description: 'Generate SOAP operation actions with SOAPAction, namespaces, sample envelopes, and fault-review guidance.',
    badge: 'WSDL',
    category: 'Contracts & collections',
    order: 30,
    launcher: 'wsdl',
    visible: true,
  },
  {
    id: 'asyncapi',
    title: 'AsyncAPI',
    description: 'Convert AsyncAPI 2.x/3.x channels into Kafka produce, consume, and request-reply actions with brokers, topics, and sample payloads.',
    badge: 'ASYNC',
    category: 'Contracts & collections',
    order: 40,
    launcher: 'asyncapi',
    visible: true,
  },
  {
    id: 'raml',
    title: 'RAML / Anypoint',
    description: 'Convert RAML files or .zip API bundles with resources, methods, examples, and OAuth2 security schemes into reviewable HTTP actions.',
    badge: 'RAML',
    category: 'Contracts & collections',
    order: 50,
    launcher: 'raml',
    visible: true,
  },
  {
    id: 'traffic_har',
    title: 'HAR Traffic',
    description: 'Convert captured browser/API traffic into HTTP actions; auto-detects Salesforce, Lightning, and Agentforce and generates a native, correlation-rich draft.',
    badge: 'HAR',
    category: 'Traffic & samples',
    order: 100,
    launcher: 'traffic_har',
    visible: true,
    modes: [
      { id: 'auto_detect', label: 'Auto-detect', description: 'Detect Salesforce traffic and emit the native Salesforce draft when found.', default: true },
      { id: 'force_generic', label: 'Force Generic HAR', description: 'Return the raw HAR-derived HTTP script while still attaching detected Salesforce review.', default: false },
    ],
  },
  {
    id: 'recorder_export',
    title: 'Recorder Export / Playwright Codegen',
    description: 'Convert a Chrome DevTools Recorder export or Playwright codegen script into a browser script with ranked selector candidates.',
    badge: 'REC',
    category: 'Traffic & samples',
    order: 110,
    launcher: 'recorder_export',
    visible: true,
  },
  {
    id: 'sample',
    title: 'Request / Response Sample',
    description: 'Build an API draft from raw HTTP, cURL, HAR, or payload examples when formal contracts are unavailable.',
    badge: 'API',
    category: 'Traffic & samples',
    order: 120,
    launcher: 'sample',
    visible: true,
    modes: [
      { id: 'standard_api', label: 'Standard API', description: 'Infer HTTP actions from raw HTTP, cURL, HAR, or structured request/response samples.', default: true },
      { id: 'java_http', label: 'Java over HTTP', description: 'Preserve opaque base64-encoded Java serialized payloads and promote the draft to java_http.', default: false },
    ],
  },
  {
    id: 'enterprise_archive',
    title: 'LoadRunner Script Archive',
    description: 'Import VuGen ZIP or USZ projects, including a package of several projects, and review each script, its settings, and migration requirements.',
    badge: 'ESA',
    category: 'Legacy & tool exports',
    order: 200,
    launcher: 'enterprise_archive',
    visible: true,
  },
  {
    id: 'jmeter',
    title: 'JMeter Test Plan',
    description: 'Convert JMeter .jmx, <jmeterTestPlan> .xml, or .zip/.usz archives into APEX Load scripts (HTTP, Kafka, gRPC, database) with warnings, unsupported elements, and scenario draft context.',
    badge: 'JMX',
    category: 'Legacy & tool exports',
    order: 210,
    launcher: 'jmeter',
    visible: true,
  },
  {
    id: 'devweb',
    title: 'DevWeb Source',
    description: 'Convert DevWeb JavaScript assets into HTTP, WebSocket, or gRPC script drafts for review.',
    badge: 'DEV',
    category: 'Legacy & tool exports',
    order: 220,
    launcher: 'devweb',
    visible: true,
  },
  {
    id: 'k6',
    title: 'k6 Script',
    description: 'Convert supported k6 HTTP flows into APEX Load actions and preserve unsupported JavaScript for review.',
    badge: 'k6',
    category: 'Legacy & tool exports',
    order: 230,
    launcher: 'k6',
    visible: true,
  },
  {
    id: 'cloudtest',
    title: 'Akamai CloudTest Export',
    description: 'Inspect CloudTest XML/ZIP exports into fixture-gated Clip scripts, Composition scenarios, and preserved review artifacts.',
    badge: 'CT',
    category: 'Legacy & tool exports',
    order: 240,
    launcher: 'cloudtest',
    visible: true,
  },
  {
    id: 'eventhubs_capture',
    title: 'Event Hubs Capture',
    description: 'Seed native Event Hubs producer actions from Azure Event Hubs Capture files or any Avro data file.',
    badge: 'EH',
    category: 'Messaging & cloud artifacts',
    order: 300,
    launcher: 'eventhubs_capture',
    visible: true,
  },
  {
    id: 'broker_config',
    title: 'Broker Config',
    description: 'Import IBM MQ MQSC or JMS JNDI broker configuration into a JMS topology draft.',
    badge: 'JMS',
    category: 'Messaging & cloud artifacts',
    order: 310,
    launcher: 'broker_config',
    visible: true,
  },
  {
    id: 'oracle_ebusiness_review',
    title: 'Oracle E-Business / Siebel Review',
    description: 'Review Oracle E-Business, Oracle NCA, and Siebel assets for package signals, correlation packs, and execution posture.',
    badge: 'EBS',
    category: 'Reviews',
    order: 400,
    launcher: 'oracle_ebusiness_review',
    visible: true,
  },
]

function importSurfacesFromCapabilities(response: { import_surfaces?: AuthoringImportSurface[] }): AuthoringImportSurface[] {
  if (Array.isArray(response.import_surfaces)) {
    return response.import_surfaces
  }
  return defaultImportSurfaces
}

function policyAllowsFeature(
  policy: { features: Array<{ id: string; effective_enabled: boolean }> } | null | undefined,
  featureId: string,
) {
  return policy?.features.some(feature => feature.id === featureId && feature.effective_enabled) === true
}

function policyFilteredImportSurfaces(
  response: { import_surfaces?: AuthoringImportSurface[]; feature_policy?: { features: Array<{ id: string; effective_enabled: boolean }> } },
  projectId?: string,
) {
  const surfaces = importSurfacesFromCapabilities(response)
  if (!projectId || !response.feature_policy) return surfaces
  return surfaces.filter(surface => policyAllowsFeature(response.feature_policy, `script_import.${surface.id}`))
}

// Sources in this category are reviewed, not imported into a script.
const REVIEW_SOURCE_CATEGORY = 'Reviews'

function groupImportSurfaces(surfaces: AuthoringImportSurface[]): Array<{ category: string; surfaces: AuthoringImportSurface[] }> {
  const groups = new Map<string, AuthoringImportSurface[]>()
  surfaces
    .filter(surface => surface.visible)
    .sort((a, b) => a.order - b.order || a.title.localeCompare(b.title))
    .forEach(surface => {
      const entries = groups.get(surface.category) || []
      entries.push(surface)
      groups.set(surface.category, entries)
    })
  return Array.from(groups.entries()).map(([category, entries]) => ({ category, surfaces: entries }))
}

function getExistingScriptSearchText(script: StoredScript) {
  return [
    script.name,
    script.protocol,
    script.version,
    script.authoring_health?.status,
    script.authoring_health?.score,
    script.scenario_count,
    formatShortDate(script.last_run_at),
    ...getScriptReleaseNames(script),
  ].filter(value => value !== undefined && value !== null).join(' ').toLowerCase()
}

function isSalesforceFamilyTemplate(template: AuthoringTemplate) {
  const text = [
    template.id,
    template.name,
    template.description,
    template.protocol,
    template.use_case,
    ...(template.tags || []),
  ].join(' ').toLowerCase()
  return ['agentforce', 'salesforce', 'mulesoft', 'sse', 'oauth2'].some(signal => text.includes(signal))
}

function templateRuntimeReferences(template: AuthoringTemplate) {
  const content = JSON.stringify(template.script || {})
  const refs = new Set<string>()
  const pattern = /\{\{(env|secret)\.([A-Za-z0-9_.-]+)[^}]*\}\}/g
  let match: RegExpExecArray | null
  while ((match = pattern.exec(content)) !== null) {
    refs.add(`${match[1]}.${match[2]}`)
  }
  return Array.from(refs).sort((a, b) => a.localeCompare(b))
}

function compareExistingScripts(a: StoredScript, b: StoredScript, key: ExistingScriptSortKey) {
  if (key === 'usage') {
    return (a.scenario_count || 0) - (b.scenario_count || 0)
  }
  if (key === 'associated_releases') {
    return (a.associated_releases || []).length - (b.associated_releases || []).length
  }
  if (key === 'created_at') {
    const aTime = Date.parse(a.created_at || '')
    const bTime = Date.parse(b.created_at || '')
    return (Number.isNaN(aTime) ? 0 : aTime) - (Number.isNaN(bTime) ? 0 : bTime)
  }
  if (key === 'last_run') {
    const aTime = Date.parse(a.last_run_at || a.created_at || '')
    const bTime = Date.parse(b.last_run_at || b.created_at || '')
    return (Number.isNaN(aTime) ? 0 : aTime) - (Number.isNaN(bTime) ? 0 : bTime)
  }
  if (key === 'health') {
    return `${a.authoring_health?.status || 'not_scored'} ${a.authoring_health?.score ?? -1}`.localeCompare(`${b.authoring_health?.status || 'not_scored'} ${b.authoring_health?.score ?? -1}`)
  }
  return a.name.localeCompare(b.name)
}

export default function ScriptCreateOptions({
  projectId,
  policyRefreshSignal,
  onBack,
  onStartApiScript,
  onStartSoapScript,
  onStartJavaHttpScript,
  onStartWebSocketScript,
  onStartGrpcScript,
  onStartDatabaseScript,
  onStartNetworkScript,
  onStartWebScript,
  onOpenRecorder,
  onStartJmsScript,
  onStartKafkaScript,
  onStartTemplateScript,
  onComposeComponent,
  onOpenImportSurface,
  scripts = [],
  onStartExistingScript,
  canMigrateSecrets = false,
  workflow,
  onWorkflowChange,
  category,
  onCategoryChange,
}: Props) {
  const api = useApi()
  const hasTopbarContributionProvider = useHasTopbarContributionProvider()
  const companionRail = useWorkspaceCompanionRailState('apexload.scriptCreate')
  const [selectedHelpTarget, setSelectedHelpTarget] = useState<WorkspaceHelpTopicTarget | null>(null)
  const { callbackRef: helpSelectionCallbackRef } = useWorkspaceHelpSelection(setSelectedHelpTarget)
  const [templates, setTemplates] = useState<AuthoringTemplate[]>([])
  const [components, setComponents] = useState<AuthoringComponent[]>([])
  // Templates and blocks load together; until they do (or if they fail) the
  // tabs show no count and the panels say so, rather than an empty catalog.
  const [authoringCatalog, setAuthoringCatalog] = useState<{ status: 'loading' | 'ready' | 'error'; error?: string }>({ status: 'loading' })
  const [importSurfaces, setImportSurfaces] = useState<AuthoringImportSurface[]>([])
  const [importSurfacesLoading, setImportSurfacesLoading] = useState(Boolean(projectId))
  const [importSurfacesError, setImportSurfacesError] = useState('')
  const [sourceQuery, setSourceQuery] = useState('')
  const [importCategory, setImportCategory] = useState<string>('all')
  const [featurePolicy, setFeaturePolicy] = useState<{ features: Array<{ id: string; effective_enabled: boolean }> } | null>(null)
  const [featurePolicyResolved, setFeaturePolicyResolved] = useState(!projectId)
  const [internalWorkflow, setInternalWorkflow] = useState<CreateWorkflow>('start-new')
  const [existingScriptQuery, setExistingScriptQuery] = useState('')
  const [existingScriptProtocol, setExistingScriptProtocol] = useState('all')
  const [existingScriptHealth, setExistingScriptHealth] = useState('all')
  const [existingScriptSort, setExistingScriptSort] = useState<{ key: ExistingScriptSortKey; direction: ExistingScriptSortDirection }>({ key: 'name', direction: 'asc' })
  const [internalCategory, setInternalCategory] = useState<StartNewCategory>('editors')
  const startNewCategory = category ?? internalCategory
  const setStartNewCategory = useCallback((nextCategory: StartNewCategory) => {
    if (onCategoryChange) {
      onCategoryChange(nextCategory)
      return
    }
    setInternalCategory(nextCategory)
  }, [onCategoryChange])
  const [sourceSecretMigrationAllowed, setSourceSecretMigrationAllowed] = useState(false)
  const [migrateExistingSecrets, setMigrateExistingSecrets] = useState(false)
  const activeWorkflow = workflow ?? internalWorkflow
  const setActiveWorkflow = useCallback((nextWorkflow: CreateWorkflow) => {
    if (onWorkflowChange) {
      onWorkflowChange(nextWorkflow)
      return
    }
    setInternalWorkflow(nextWorkflow)
  }, [onWorkflowChange])

  const existingScriptProtocols = useMemo(() => {
    return Array.from(new Set(scripts.map(script => script.protocol).filter(Boolean))).sort((a, b) => a.localeCompare(b))
  }, [scripts])

  const existingScriptHealthStatuses = useMemo(() => {
    return Array.from(new Set(scripts.map(script => script.authoring_health?.status || 'not_scored'))).sort((a, b) => a.localeCompare(b))
  }, [scripts])

  const visibleExistingScripts = useMemo(() => {
    const query = existingScriptQuery.trim().toLowerCase()
    return scripts
      .filter(script => existingScriptProtocol === 'all' || script.protocol === existingScriptProtocol)
      .filter(script => existingScriptHealth === 'all' || (script.authoring_health?.status || 'not_scored') === existingScriptHealth)
      .filter(script => !query || getExistingScriptSearchText(script).includes(query))
      .slice()
      .sort((a, b) => {
        const result = compareExistingScripts(a, b, existingScriptSort.key)
        const adjusted = existingScriptSort.direction === 'asc' ? result : -result
        return adjusted || a.name.localeCompare(b.name)
      })
  }, [existingScriptHealth, existingScriptProtocol, existingScriptQuery, existingScriptSort, scripts])

  const requestExistingScriptSort = (key: ExistingScriptSortKey) => {
    setExistingScriptSort(prev => {
      if (prev.key === key) {
        return { key, direction: prev.direction === 'asc' ? 'desc' : 'asc' }
      }
      return { key, direction: key === 'usage' || key === 'associated_releases' || key === 'created_at' || key === 'last_run' ? 'desc' : 'asc' }
    })
  }

  const existingAriaSort = (key: ExistingScriptSortKey): 'ascending' | 'descending' | 'none' => existingScriptSort.key !== key ? 'none' : existingScriptSort.direction === 'asc' ? 'ascending' : 'descending'

  const renderExistingSortLabel = (key: ExistingScriptSortKey, label: string) => (
    <>{label} <SortIndicator active={existingScriptSort.key === key} direction={existingScriptSort.direction} /></>
  )

  const resetExistingScriptFilters = () => {
    setExistingScriptQuery('')
    setExistingScriptProtocol('all')
    setExistingScriptHealth('all')
    setExistingScriptSort({ key: 'name', direction: 'asc' })
  }

  const featureEnabled = useCallback((id: string) => !projectId || (featurePolicyResolved && (!featurePolicy || policyAllowsFeature(featurePolicy, id))), [featurePolicy, featurePolicyResolved, projectId])
  const blankEditorRows: Array<{
    id: string
    type: string
    typeClass?: string
    name: string
    description: string
    primary?: boolean
    onSelect: () => void
  }> = [
    {
      id: 'web',
      type: 'WEB',
      typeClass: 'web',
      name: 'Web/HTML Visual Editor',
      description: 'Build a browser-level script that interacts with the page like a user.',
      primary: true,
      onSelect: onStartWebScript,
    },
    {
      id: 'api',
      type: 'API',
      name: 'API Visual Editor',
      description: 'Build a protocol-level script from requests and reusable action definitions.',
      primary: true,
      onSelect: onStartApiScript,
    },
    {
      id: 'soap',
      type: 'SOAP',
      name: 'Web services (SOAP)',
      description: 'Create a SOAP draft with WS-Security, namespaces, fault handling, and SOAPAction support.',
      onSelect: onStartSoapScript,
    },
    {
      id: 'java-http',
      type: 'JAVA',
      name: 'Java over HTTP',
      description: 'Create a first-class Java-over-HTTP draft with the java_serialized_object_base64 codec and embedded helper execution on the HTTP transport.',
      onSelect: onStartJavaHttpScript,
    },
    {
      id: 'websocket',
      type: 'WS',
      name: 'WebSocket script',
      description: 'Model connect, send, receive, ping, close, handshake headers, message assertions, and transcript evidence.',
      onSelect: onStartWebSocketScript,
    },
    {
      id: 'grpc',
      type: 'gRPC',
      name: 'gRPC script',
      description: 'Start unary or streaming calls with reflection/proto setup, metadata, status checks, and message-count assertions.',
      onSelect: onStartGrpcScript,
    },
    {
      id: 'database',
      type: 'DB',
      name: 'Database script',
      description: 'Author query, exec, transaction, bind, row/scalar assertion, extractor, and read-only fixture flows.',
      onSelect: onStartDatabaseScript,
    },
    {
      id: 'network',
      type: 'NET',
      name: 'Network protocol script',
      description: 'Build DNS, TCP, UDP, FTP, SMTP, POP3, IMAP, LDAP, and Winsock-style probes with transcript evidence.',
      onSelect: onStartNetworkScript,
    },
    {
      id: 'jms',
      type: 'JMS',
      typeClass: 'jms',
      name: 'JMS Solace script',
      description: 'Create a reusable JMS script draft for Solace publish/consume flows.',
      primary: true,
      onSelect: onStartJmsScript,
    },
    {
      id: 'kafka',
      type: 'KFK',
      typeClass: 'jms',
      name: 'Kafka script',
      description: 'Author Kafka produce, consume, and request-reply flows with brokers, topics, partition keys, and offset/lag assertions.',
      primary: true,
      onSelect: onStartKafkaScript,
    },
  ].filter(row => featureEnabled(row.id === 'java-http'
    ? 'script_editor.java_http'
    : row.id === 'web'
      ? 'script_editor.browser'
      : `script_editor.${row.id}`))
    // The recommended editors first (the order they are listed in), then the rest.
    .sort((a, b) => Number(Boolean(b.primary)) - Number(Boolean(a.primary)))
  const catalogReady = authoringCatalog.status === 'ready'
  const startNewCategoryTabs: Array<{ id: StartNewCategory, label: string, count: number | null }> = useMemo(() => [
    ...(featureEnabled('script_builder.starter_templates') ? [{ id: 'templates' as const, label: 'Starter templates', count: catalogReady ? templates.length : null }] : []),
    ...(featureEnabled('script_builder.blank_editors') ? [{ id: 'editors' as const, label: 'Blank & assisted editors', count: blankEditorRows.length }] : []),
    ...(featureEnabled('script_builder.reusable_blocks') ? [{ id: 'blocks' as const, label: 'Reusable blocks', count: catalogReady ? components.length : null }] : []),
  ], [blankEditorRows.length, catalogReady, components.length, featureEnabled, templates.length])

  useEffect(() => {
    if (!projectId || !featurePolicy) return
    const availableWorkflows: CreateWorkflow[] = [
      ...(featureEnabled('script_builder.existing_scripts') ? ['existing' as const] : []),
      ...(startNewCategoryTabs.length > 0 ? ['start-new' as const] : []),
      ...(featureEnabled('script_builder.imports') ? ['source' as const] : []),
    ]
    if (!availableWorkflows.includes(activeWorkflow) && availableWorkflows[0]) {
      setActiveWorkflow(availableWorkflows[0])
    }
    if (!startNewCategoryTabs.some(tab => tab.id === startNewCategory) && startNewCategoryTabs[0]) {
      setStartNewCategory(startNewCategoryTabs[0].id)
    }
  }, [activeWorkflow, featureEnabled, featurePolicy, projectId, setActiveWorkflow, setStartNewCategory, startNewCategory, startNewCategoryTabs])

  // Only the latest load applies: a Retry for an earlier project that answers
  // late must not replace the current project's catalog.
  const authoringCatalogRequestRef = useRef(0)
  const loadAuthoringCatalog = useCallback((isCancelled: () => boolean = () => false) => {
    const request = ++authoringCatalogRequestRef.current
    const superseded = () => isCancelled() || authoringCatalogRequestRef.current !== request
    setAuthoringCatalog({ status: 'loading' })
    return Promise.all([
      api.listAuthoringTemplates(projectId ? { projectId } : undefined),
      api.listAuthoringComponents(projectId ? { projectId } : undefined),
    ])
      .then(([templateResponse, componentResponse]) => {
        if (superseded()) return
        setTemplates(templateResponse.templates || [])
        setComponents(componentResponse.components || [])
        setAuthoringCatalog({ status: 'ready' })
      })
      .catch(error => {
        if (superseded()) return
        setTemplates([])
        setComponents([])
        setAuthoringCatalog({ status: 'error', error: error instanceof Error ? error.message : 'Unable to load starter templates and reusable blocks.' })
      })
  }, [api, projectId])

  useEffect(() => {
    let cancelled = false
    void loadAuthoringCatalog(() => cancelled)
    return () => {
      cancelled = true
    }
  }, [loadAuthoringCatalog])

  useEffect(() => {
    if (!canMigrateSecrets || typeof api.getSystemSettings !== 'function') {
      setSourceSecretMigrationAllowed(false)
      setMigrateExistingSecrets(false)
      return
    }
    let cancelled = false
    void api.getSystemSettings()
      .then(settings => {
        if (cancelled) return
        const allowed = settings.script_imports?.allow_source_secret_migration === true
        setSourceSecretMigrationAllowed(allowed)
        if (!allowed) setMigrateExistingSecrets(false)
      })
      .catch(() => {
        if (!cancelled) {
          setSourceSecretMigrationAllowed(false)
          setMigrateExistingSecrets(false)
        }
      })
    return () => {
      cancelled = true
    }
  }, [api, canMigrateSecrets])

  const startExistingScript = (script: StoredScript) => {
    if (!onStartExistingScript) return
    if (canMigrateSecrets) {
      onStartExistingScript(script, { migrateSecrets: migrateExistingSecrets })
      return
    }
    onStartExistingScript(script)
  }

  // One fetch shared by the mount/refresh effect and the Retry button. They
  // previously duplicated this call and cleared different state on failure,
  // leaving Retry with a stale feature policy behind an unresolved flag.
  const loadImportSurfaces = useCallback((isCancelled: () => boolean = () => false) => {
    setImportSurfacesLoading(true)
    setImportSurfacesError('')
    setFeaturePolicyResolved(false)
    return api.listAuthoringCapabilities(projectId)
      .then(response => {
        if (isCancelled()) return
        setImportSurfaces(policyFilteredImportSurfaces(response, projectId))
        setFeaturePolicy(response.feature_policy || null)
        setFeaturePolicyResolved(true)
      })
      .catch(error => {
        if (isCancelled()) return
        setImportSurfaces([])
        setFeaturePolicy(null)
        setFeaturePolicyResolved(false)
        setImportSurfacesError(error instanceof Error ? error.message : 'Unable to load import source capabilities.')
      })
      .finally(() => {
        if (!isCancelled()) setImportSurfacesLoading(false)
      })
  }, [api, projectId])

  useEffect(() => {
    let cancelled = false
    void loadImportSurfaces(() => cancelled)
    return () => {
      cancelled = true
    }
  }, [loadImportSurfaces, policyRefreshSignal])

  const idPrefix = useId()
  const workflowTabs: Array<{ id: CreateWorkflow; label: string; detail: string }> = [
    ...(featureEnabled('script_builder.existing_scripts') ? [{ id: 'existing' as const, label: 'Copy', detail: 'Copy a saved script into a new editable draft.' }] : []),
    ...(startNewCategoryTabs.length > 0 ? [{ id: 'start-new' as const, label: 'Create', detail: 'Use templates, reusable blocks, or blank protocol editors.' }] : []),
    ...(featureEnabled('script_builder.imports') ? [{ id: 'source' as const, label: 'Import', detail: 'Generate or migrate scripts from contracts, collections, traffic captures, source archives, and legacy tool exports.' }] : []),
  ]
  const visibleImportSurfaces = importSurfaces.filter(surface => surface.visible)
  const importSurfaceCategories = useMemo(
    () => groupImportSurfaces(visibleImportSurfaces),
    [visibleImportSurfaces],
  )
  const activeImportCategory = importCategory === 'all' || importSurfaceCategories.some(group => group.category === importCategory)
    ? importCategory
    : 'all'
  const importCategoryTabs = useMemo(
    () => [
      { id: 'all', label: 'All', count: visibleImportSurfaces.length },
      ...importSurfaceCategories.map(group => ({
        id: group.category,
        label: group.category,
        count: group.surfaces.length,
      })),
    ],
    [importSurfaceCategories, visibleImportSurfaces.length],
  )
  const sortedVisibleImportSurfaces = useMemo(
    () => [...visibleImportSurfaces].sort((a, b) => a.order - b.order || a.title.localeCompare(b.title)),
    [visibleImportSurfaces],
  )
  const filteredImportSurfaces = useMemo(() => {
    const trimmed = sourceQuery.trim().toLowerCase()
    const terms = trimmed ? trimmed.split(/\s+/) : []
    return sortedVisibleImportSurfaces.filter(surface => {
      if (terms.length > 0) {
        const text = [surface.title, surface.description, surface.category, surface.badge, surface.id,
          ...(surface.protocols || []),
          ...(surface.modes || []).flatMap(mode => [mode.label, mode.description])].join(' ').toLowerCase()
        return terms.every(term => text.includes(term))
      }
      return activeImportCategory === 'all' || surface.category === activeImportCategory
    })
  }, [activeImportCategory, sortedVisibleImportSurfaces, sourceQuery])
  const authoringCatalogState = authoringCatalog.status === 'loading'
    ? <div className="script-create-empty" role="status">Loading starter templates and reusable blocks…</div>
    : (
      <div className="script-create-empty" role="alert">
        <p>Starter templates and reusable blocks could not be loaded. {authoringCatalog.error}</p>
        <button type="button" className="btn btn-sm btn-secondary" onClick={() => void loadAuthoringCatalog()}>Retry</button>
      </div>
    )

  const authoringHelpTopic: WorkspaceHelpTopic = useMemo(() => {
    if (activeWorkflow === 'existing') {
      return {
        id: 'script-create-existing',
        eyebrow: 'Script builder · Copy',
        title: 'Start from an existing script',
        summary: 'Duplicate a validated script from the project library into an editable draft with a new name and fresh revision history.',
        points: [
          'Check health and secret status badges before copying so missing credentials or unpinned pools are clear up front.',
          'Review scenario usage and associated releases to verify you are cloning the intended baseline flow.',
        ],
        docsHref: '#/docs?guide=user-guide&article=authoring',
        docsLabel: 'Script authoring guide',
      }
    }
    if (activeWorkflow === 'source') {
      return {
        id: 'script-create-import',
        eyebrow: 'Script builder · Import',
        title: 'Import or review source assets',
        summary: 'Convert OpenAPI, HAR captures, JMeter plans, Bruno collections, or VuGen archives into native APEX scripts with pre-save correlation and credential review.',
        points: [
          'Use Request / Response Sample for quick curl or raw HTTP snippets.',
          'Configure extracted secret references under Shared assets → Secrets before replaying.',
        ],
        relatedLinks: [
          { label: 'Shared assets → Secrets', href: '#/shared-assets?section=secrets' },
          { label: 'LoadRunner import guide', href: '#/docs?guide=user-guide&article=lr-web' },
        ],
        docsHref: '#/docs?guide=user-guide&article=imports',
        docsLabel: 'Import & authoring guide',
      }
    }
    return {
      id: `script-create-start-${startNewCategory}`,
      eyebrow: 'Script builder · Create',
      title: startNewCategory === 'templates'
        ? 'Starter templates'
        : startNewCategory === 'blocks'
          ? 'Reusable blocks'
          : 'Protocol & recorder editors',
      summary: startNewCategory === 'templates'
        ? 'Seed HTTP, API, database, or messaging drafts with pre-wired assertions, parameterization, and pacing defaults.'
        : startNewCategory === 'blocks'
          ? 'Start from curated authentication flows, teardown blocks, or request groups composed into reusable script building blocks.'
          : 'Launch Recording Studio to capture real browser/device journeys or open a clean protocol editor directly.',
      points: [
        'Use Recording Studio for multi-step web journeys and automatic correlation suggestions.',
        'Save drafts once generated, then iterate with 1-VUser Debug before scheduling load runs.',
      ],
      relatedLinks: [
        { label: 'Shared assets → Data pools', href: '#/shared-assets?section=test-data' },
      ],
      docsHref: '#/docs?guide=user-guide&article=authoring',
      docsLabel: 'Script authoring guide',
    }
  }, [activeWorkflow, startNewCategory])

  const activeHelpTopic = useMemo(
    () => resolveScriptBuilderHelpTopic(selectedHelpTarget?.key, {
      scripts,
      templates,
      components,
      importSurfaces: visibleImportSurfaces,
      editors: blankEditorRows,
    }),
    [blankEditorRows, components, scripts, selectedHelpTarget?.key, templates, visibleImportSurfaces],
  )

  return (
    <div className="page">
      <div
        ref={helpSelectionCallbackRef}
        className={`workspace-companion-layout${companionRail.collapsed ? ' right-rail-collapsed' : ''}`}
      >
        <div className="workspace-companion-main">
      <div className="page-header">
        <div>
          <h2>Create script</h2>
          <p className="page-subtitle">Copy a saved script, create a new one, record a browser flow, or import from a source asset.</p>
        </div>
        {!hasTopbarContributionProvider && (
          <PageViewToggle
            value="create-options"
            ariaLabel="Script page view"
            className="script-page-toggle"
            onChange={view => {
              if (view === 'library') onBack()
            }}
            options={[
              { value: 'library', label: 'Script library' },
              { value: 'create-options', label: 'Script builder' },
            ]}
          />
        )}
      </div>

      {projectId && !featurePolicyResolved && (
        importSurfacesLoading
          ? <div className="script-create-empty" role="status">Loading domain feature access…</div>
          : <div className="script-create-empty" role="alert">
              <p>{importSurfacesError || 'Unable to load domain feature access.'}</p>
              <button type="button" className="btn btn-sm btn-secondary" onClick={() => void loadImportSurfaces()}>Retry</button>
            </div>
      )}

      <div className="script-workflow-picker">
        {/* The three ways to start here are tabs of this page; Record opens Recording Studio. */}
        {workflowTabs.length > 0 && (
          <div className="script-workflow-tabs-panel">
            <TabList className="script-workflow-tabs" aria-label="Script creation workflows">
              {workflowTabs.map(tab => (
                <div
                  key={tab.id}
                  role="none"
                  className={`script-workflow-card-wrap${activeWorkflow === tab.id ? ' active' : ''}`}
                >
                  <button
                    type="button"
                    role="tab"
                    id={`${idPrefix}-tab-${tab.id}`}
                    aria-selected={activeWorkflow === tab.id}
                    aria-controls={activeWorkflow === tab.id ? `${idPrefix}-panel-${tab.id}` : undefined}
                    aria-describedby={`${idPrefix}-tab-${tab.id}-detail`}
                    tabIndex={activeWorkflow === tab.id ? 0 : -1}
                    className={`script-workflow-card ${activeWorkflow === tab.id ? 'active' : ''}`}
                    data-help-topic={`workflow.${tab.id}`}
                    onClick={() => setActiveWorkflow(tab.id)}
                  >
                    <strong id={`${idPrefix}-tab-${tab.id}-label`}>{tab.label}</strong>
                  </button>
                  <small id={`${idPrefix}-tab-${tab.id}-detail`} className="script-workflow-card-detail">{tab.detail}</small>
                </div>
              ))}
            </TabList>
          </div>
        )}
        {featureEnabled('script_builder.browser_recording') && (
          <div className="script-workflow-card-wrap script-workflow-link-wrap">
            <button type="button" className="script-workflow-card script-workflow-link" aria-describedby={`${idPrefix}-record-detail`} data-help-topic="workflow.record" onClick={onOpenRecorder}>
              <strong id={`${idPrefix}-record-label`}>Record</strong>
            </button>
            <small id={`${idPrefix}-record-detail`} className="script-workflow-card-detail">Opens Recording Studio to capture a user journey and review it before save.</small>
            <span className="script-workflow-link-arrow" aria-hidden="true">→</span>
          </div>
        )}
      </div>

      <div className="script-create-lanes compact">
        {activeWorkflow === 'existing' && (
          <section className="script-create-lane api full" role="tabpanel" id={`${idPrefix}-panel-existing`} aria-labelledby={`${idPrefix}-tab-existing-label`}>
            <div className="script-create-lane-header">
              <span className="script-create-kicker">Script library</span>
              <h2>Copy a script</h2>
              <p>Choose a saved script to open a new editable copy. Saving creates a separate script; the original remains unchanged.</p>
            </div>
            <div className="script-create-existing-toolbar">
              <label data-help-topic="copy.search">
                <span>Search scripts</span>
                <input
                  type="search" autoComplete="off"
                  value={existingScriptQuery}
                  onChange={event => setExistingScriptQuery(event.target.value)}
                  placeholder="Find by script, protocol, release, health, or version…"
                />
              </label>
              <label data-help-topic="copy.protocol">
                <span>Protocol</span>
                <select value={existingScriptProtocol} onChange={event => setExistingScriptProtocol(event.target.value)}>
                  <option value="all">All protocols</option>
                  {existingScriptProtocols.map(protocol => (
                    <option key={protocol} value={protocol}>{protocol.toUpperCase()}</option>
                  ))}
                </select>
              </label>
              <label data-help-topic="copy.health">
                <span>Health</span>
                <select value={existingScriptHealth} onChange={event => setExistingScriptHealth(event.target.value)}>
                  <option value="all">All health</option>
                  {existingScriptHealthStatuses.map(status => (
                    <option key={status} value={status}>{formatScriptStatus(status)}</option>
                  ))}
                </select>
              </label>
              <button type="button" className="script-create-existing-reset" data-help-topic="copy.reset" onClick={resetExistingScriptFilters}>Reset</button>
            </div>
            <div className="script-create-existing-summary">
              {visibleExistingScripts.length} of {scripts.length} script{scripts.length === 1 ? '' : 's'}
            </div>
            {canMigrateSecrets && sourceSecretMigrationAllowed && (
              <label className="credentials-source-migration script-create-secret-migration" data-help-topic="copy.migrate-secrets">
                <input
                  type="checkbox"
                  checked={migrateExistingSecrets}
                  onChange={event => setMigrateExistingSecrets(event.target.checked)}
                />
                <span>
                  Import detected credential values
                  <small>Admin-only and create-only. Existing project secrets are never overwritten.</small>
                </span>
              </label>
            )}
            {scripts.length > 0 ? (
              <div className="script-create-existing-table-wrap workspace-table-scroll">
                <table className="script-create-existing-table workspace-data-table">
                  <thead>
                    <tr>
                      <th scope="col" aria-sort={existingAriaSort('name')}><button type="button" data-help-topic="copy.col.name" onClick={() => requestExistingScriptSort('name')}>{renderExistingSortLabel('name', 'Script')}</button></th>
                      <th scope="col" aria-sort={existingAriaSort('health')}><button type="button" data-help-topic="copy.col.health" onClick={() => requestExistingScriptSort('health')}>{renderExistingSortLabel('health', 'Health')}</button></th>
                      <th scope="col" aria-sort={existingAriaSort('usage')}><button type="button" data-help-topic="copy.col.usage" onClick={() => requestExistingScriptSort('usage')}>{renderExistingSortLabel('usage', 'Usage')}</button></th>
                      <th scope="col" aria-sort={existingAriaSort('associated_releases')}><button type="button" data-help-topic="copy.col.releases" onClick={() => requestExistingScriptSort('associated_releases')}>{renderExistingSortLabel('associated_releases', 'Run releases')}</button></th>
                      <th scope="col" aria-sort={existingAriaSort('created_at')}><button type="button" data-help-topic="copy.col.created" onClick={() => requestExistingScriptSort('created_at')}>{renderExistingSortLabel('created_at', 'Created')}</button></th>
                      <th scope="col" aria-sort={existingAriaSort('last_run')}><button type="button" data-help-topic="copy.col.last_run" onClick={() => requestExistingScriptSort('last_run')}>{renderExistingSortLabel('last_run', 'Last run')}</button></th>
                      <th scope="col" className="workspace-col-actions">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visibleExistingScripts.map(script => {
                      const healthCounts = authoringHealthCounts(script)
                      const scenarioRunReleases = scenarioRunReleaseList(script)
                      const runReleases = releaseList(script)
                      return (
                        <tr key={script.id} data-help-topic={`copy.row:${script.id}`}>
                          <td className="cell-name">
                            <button type="button" className="script-create-existing-name" onClick={() => startExistingScript(script)}>
                              {script.name}
                            </button>
                            <div className="script-table-meta">
                              <span className="protocol-badge">{script.protocol}</span>
                              <span className="script-health-token script-version-token">v{script.version || '—'}</span>
                              <ObjectInfoBadge name={script.name} refKey={script.ref_key} createdAt={script.created_at} activity={script.activity} />
                            </div>
                          </td>
                          <td aria-label="Authoring health">
                            <div className="script-health-badges">
                              <ScriptHealthBadge name={script.name} health={script.authoring_health} inputs={prioritizeHealthInputs(script.authoring_health?.inputs || [])} />
                              {healthCounts.blockers > 0 && <HealthCountBadge tone="danger" icon="cross" count={healthCounts.blockers} label={`${healthCounts.blockers} ${healthCounts.blockers === 1 ? 'blocker' : 'blockers'}`} />}
                              {healthCounts.warnings > 0 && <HealthCountBadge tone="warning" icon="alert" count={healthCounts.warnings} label={`${healthCounts.warnings} ${healthCounts.warnings === 1 ? 'warning' : 'warnings'}`} />}
                            </div>
                          </td>
                          <td aria-label="Scenario usage">
                            <div className="script-table-usage">
                              <strong>{formatScenarioCount(script)}</strong>
                              {scenarioRunReleases && <span>{scenarioRunReleases}</span>}
                            </div>
                          </td>
                          <td aria-label="Associated releases">
                            {runReleases ? <div className="script-table-usage"><span>{runReleases}</span></div> : <span className="cell-muted">—</span>}
                          </td>
                          <td className="cell-muted">{formatShortDate(script.created_at)}</td>
                          <td className="cell-muted">{formatShortDate(script.last_run_at)}</td>
                          <td className="workspace-col-actions">
                            <button type="button" className="script-create-existing-action" aria-label={`Copy ${script.name}`} onClick={() => startExistingScript(script)}>Copy</button>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
                {visibleExistingScripts.length === 0 && (
                  <div className="script-create-empty">No saved scripts match these filters.</div>
                )}
              </div>
            ) : (
              <div className="script-create-empty">No saved scripts are available to copy yet.</div>
            )}
          </section>
        )}

        {activeWorkflow === 'start-new' && (
          <section className="script-create-lane api full" role="tabpanel" id={`${idPrefix}-panel-start-new`} aria-labelledby={`${idPrefix}-tab-start-new-label`}>
            <div className="script-create-lane-header">
              <span className="script-create-kicker">New draft authoring</span>
              <h2>Create a script</h2>
              <p>Choose a starter template, compose a reusable block, or open a blank protocol editor for a new draft.</p>
            </div>
            <TabList className="script-create-category-tabs" role="tablist" aria-label="Start new script categories">
              {startNewCategoryTabs.map(tab => (
                <button
                  key={tab.id}
                  id={`${idPrefix}-start-cat-tab-${tab.id}`}
                  type="button"
                  role="tab"
                  aria-selected={startNewCategory === tab.id}
                  aria-controls={startNewCategory === tab.id ? `${idPrefix}-start-cat-panel-${tab.id}` : undefined}
                  className={startNewCategory === tab.id ? 'active' : ''}
                  data-help-topic={`create.cat.${tab.id}`}
                  onClick={() => setStartNewCategory(tab.id)} tabIndex={(startNewCategory === tab.id) ? 0 : -1}
                >
                  <span id={`${idPrefix}-start-cat-tab-${tab.id}-label`}>{tab.label}</span>
                  {tab.count !== null && <strong>{tab.count}</strong>}
                </button>
              ))}
            </TabList>
            <div className="script-create-choice-groups">
              {startNewCategory === 'templates' && (
              <div
                id={`${idPrefix}-start-cat-panel-templates`}
                className="script-create-choice-group"
                role="tabpanel"
                aria-labelledby={`${idPrefix}-start-cat-tab-templates-label`}
              >
                <h3 className="sr-only">Starter templates</h3>
                {authoringCatalog.status !== 'ready' ? authoringCatalogState : templates.length > 0 ? (
                  <div className="script-create-table-list workspace-table-scroll">
                    <table className="workspace-data-table">
                      <thead>
                        <tr>
                          <th>Protocol</th>
                          <th>Template</th>
                          <th>Use case</th>
                          <th>Tags</th>
                          <th>Suggested scenario</th>
                          <th className="workspace-col-actions">Actions</th>
                        </tr>
                      </thead>
                      <tbody>
                        {templates.map(template => {
                          const familyTemplate = isSalesforceFamilyTemplate(template)
                          const allRuntimeRefs = familyTemplate ? templateRuntimeReferences(template) : []
                          const runtimeRefs = allRuntimeRefs.slice(0, 6)
                          const visibleTagLimit = familyTemplate ? 2 : 3
                          const extraTagCount = Math.max(0, (template.tags?.length || 0) - visibleTagLimit)
                          return (
                            <tr key={template.id} data-help-topic={`create.template:${template.id}`}>
                              <td><span className="script-create-type-badge inline">{template.protocol.toUpperCase()}</span></td>
                              <td className="cell-name">
                                <div>{template.name}</div>
                                <div className="script-create-table-description">{template.description}</div>
                                {runtimeRefs.length > 0 && (
                                  <div className="script-create-table-description cell-muted">
                                    Required values: {runtimeRefs.join(', ')}{allRuntimeRefs.length > 6 ? ` (+${allRuntimeRefs.length - 6} more)` : ''}
                                  </div>
                                )}
                              </td>
                              <td><span className="tag-chip use-case">{template.use_case.replace(/_/g, ' ')}</span></td>
                              <td>
                                <div className="script-create-template-tags compact">
                                  {familyTemplate && <span className="tag-chip use-case">Salesforce family</span>}
                                  {template.tags?.slice(0, visibleTagLimit).map(tag => (
                                    <span key={tag} className={`tag-chip ${['agentforce', 'salesforce', 'sse', 'oauth2'].includes(tag.toLowerCase()) ? 'use-case' : ''}`}>{tag}</span>
                                  ))}
                                  {extraTagCount > 0 && <span className="tag-chip" title={template.tags?.slice(visibleTagLimit).join(', ')}>+{extraTagCount}</span>}
                                  {!template.tags?.length && <span className="cell-muted">No tags</span>}
                                </div>
                              </td>
                              <td className="cell-muted">
                                {template.recommended_scenario
                                  ? `${template.recommended_scenario.vusers || 1} VUsers / ${template.recommended_scenario.duration || 'script default'}`
                                  : 'Not specified'}
                              </td>
                              <td className="workspace-col-actions">
                                <button
                                  type="button"
                                  className="btn btn-sm btn-secondary"
                                  style={{ whiteSpace: 'nowrap' }}
                                  aria-label={`Use ${template.name.trim() || 'template'}`}
                                  onClick={() => onStartTemplateScript(template.script)}
                                >
                                  Use
                                </button>
                              </td>
                            </tr>
                          )
                        })}
                      </tbody>
                    </table>
                  </div>
                ) : (
                  <div className="script-create-empty">No starter templates are available from this controller.</div>
                )}
              </div>
              )}

              {startNewCategory === 'editors' && (
              <div
                id={`${idPrefix}-start-cat-panel-editors`}
                className="script-create-choice-group"
                role="tabpanel"
                aria-labelledby={`${idPrefix}-start-cat-tab-editors-label`}
              >
                <h3 className="sr-only">Blank & assisted editors</h3>
                <div className="script-create-table-list workspace-table-scroll">
                  <table className="workspace-data-table">
                    <thead>
                      <tr>
                        <th>Type</th>
                        <th>Editor</th>
                        <th>Description</th>
                        <th className="workspace-col-actions">Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {blankEditorRows.map(row => (
                        <tr key={row.id} data-help-topic={`create.editor:${row.id}`}>
                          <td><span className={`script-create-type-badge inline ${row.typeClass || ''}`}>{row.type}</span></td>
                          <td className="cell-name">
                            {row.name}
                            {row.primary && <span className="tag-chip script-create-recommended">Recommended</span>}
                          </td>
                          <td><div className="script-create-table-description">{row.description}</div></td>
                          <td className="workspace-col-actions">
                            <button
                              type="button"
                              className="btn btn-sm btn-secondary"
                              style={{ whiteSpace: 'nowrap' }}
                              aria-label={`Open ${row.name.trim() || 'editor'}`}
                              onClick={row.onSelect}
                            >
                              Open
                            </button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </div>
              )}

              {startNewCategory === 'blocks' && (
              <div
                id={`${idPrefix}-start-cat-panel-blocks`}
                className="script-create-choice-group"
                role="tabpanel"
                aria-labelledby={`${idPrefix}-start-cat-tab-blocks-label`}
              >
                <h3 className="sr-only">Reusable blocks</h3>
                {authoringCatalog.status !== 'ready' ? authoringCatalogState : components.length > 0 ? (
                  <div className="script-create-table-list workspace-table-scroll">
                    <table className="workspace-data-table">
                      <thead>
                        <tr>
                          <th>Kind</th>
                          <th>Block</th>
                          <th>Protocols</th>
                          <th>Tags</th>
                          <th className="workspace-col-actions">Actions</th>
                        </tr>
                      </thead>
                      <tbody>
                        {components.map(component => (
                          <tr key={component.id} data-help-topic={`create.block:${component.id}`}>
                            <td><span className="script-create-type-badge inline">{component.kind.replace(/_/g, ' ')}</span></td>
                            <td className="cell-name">
                              <div>{component.name}</div>
                              <div className="script-create-table-description">{component.summary}</div>
                            </td>
                            <td>{component.protocols.includes('*') ? 'All protocols' : component.protocols.join(', ')}</td>
                            <td>
                              <div className="script-create-template-tags compact">
                                {component.tags?.slice(0, 3).map(tag => <span key={tag} className="tag-chip">{tag}</span>)}
                                {(component.tags?.length || 0) > 3 && <span className="tag-chip" title={component.tags?.slice(3).join(', ')}>+{component.tags!.length - 3}</span>}
                                {!component.tags?.length && <span className="cell-muted">No tags</span>}
                              </div>
                            </td>
                            <td className="workspace-col-actions">
                              <button
                                type="button"
                                className="btn btn-sm btn-secondary"
                                style={{ whiteSpace: 'nowrap' }}
                                aria-label={`Compose ${component.name.trim() || 'block'}`}
                                onClick={() => onComposeComponent(component)}
                              >
                                Compose
                              </button>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                ) : (
                  <div className="script-create-empty">No reusable blocks are available from this controller.</div>
                )}
              </div>
              )}
            </div>
          </section>
        )}

        {activeWorkflow === 'source' && (
          <section className="script-create-lane import full" role="tabpanel" id={`${idPrefix}-panel-source`} aria-labelledby={`${idPrefix}-tab-source-label`}>
            <div className="script-create-lane-header">
              <span className="script-create-kicker">Source-driven authoring</span>
              <h2>Import from source</h2>
              <p>Choose a source format to import or review. Hover or focus any row to inspect format details and limits in Help.</p>
            </div>
            {importSurfaceCategories.length > 0 && (
              <TabList className="script-create-category-tabs" role="tablist" aria-label="Import source categories">
                {importCategoryTabs.map((tab, tabIndex) => {
                  const queryActive = Boolean(sourceQuery.trim())
                  const selected = activeImportCategory === tab.id && !queryActive
                  const focusableWhenSearching = queryActive && (
                    activeImportCategory === tab.id
                    || (!importCategoryTabs.some(candidate => candidate.id === activeImportCategory) && tabIndex === 0)
                  )
                  return (
                    <button
                      key={tab.id}
                      id={`${idPrefix}-import-cat-tab-${tab.id.replace(/[^a-z0-9]+/gi, '-').toLowerCase()}`}
                      type="button"
                      role="tab"
                      aria-selected={selected}
                      aria-controls={`${idPrefix}-import-table-panel`}
                      className={selected ? 'active' : ''}
                      data-help-topic={`import.cat:${tab.id}`}
                      tabIndex={selected || focusableWhenSearching ? 0 : -1}
                      onClick={() => {
                        setImportCategory(tab.id)
                        if (sourceQuery) setSourceQuery('')
                      }}
                    >
                      <span>{tab.label}</span>
                      <strong>{tab.count}</strong>
                    </button>
                  )
                })}
              </TabList>
            )}
            <div className="import-source-search script-create-import-toolbar">
              <label data-help-topic="import.search">
                <span>Find a source format</span>
                <input type="search" autoComplete="off" className="settings-input" value={sourceQuery} onChange={event => setSourceQuery(event.target.value)} placeholder="Search formats, protocols, or tools" />
              </label>
              {sourceQuery && <button type="button" className="btn btn-secondary" data-help-topic="import.clear" onClick={() => setSourceQuery('')}>Clear search</button>}
              {!importSurfacesLoading && !importSurfacesError && <span className="script-import-source-count" role="status">{filteredImportSurfaces.length} of {visibleImportSurfaces.length} sources</span>}
            </div>
            {activeImportCategory === REVIEW_SOURCE_CATEGORY && !sourceQuery.trim() && (
              <p className="script-create-group-note">These review source assets for execution readiness and report what they find; they do not create a script.</p>
            )}
            <div
              id={`${idPrefix}-import-table-panel`}
              role="tabpanel"
              aria-labelledby={!sourceQuery.trim() && importSurfaceCategories.length > 0
                ? `${idPrefix}-import-cat-tab-${activeImportCategory.replace(/[^a-z0-9]+/gi, '-').toLowerCase()}`
                : undefined}
              aria-label={sourceQuery.trim() || importSurfaceCategories.length === 0 ? 'Matching import sources' : undefined}
              className="script-create-import-panel"
            >
              {importSurfacesLoading && <div className="script-create-empty">Loading import sources…</div>}
              {importSurfacesError && (
                <div className="script-create-empty" role="alert">
                  <p>{importSurfacesError}</p>
                  <button type="button" className="btn btn-sm btn-secondary" onClick={() => void loadImportSurfaces()}>Retry</button>
                </div>
              )}
              {!importSurfacesLoading && !importSurfacesError && filteredImportSurfaces.length === 0 && (
                <div className="script-create-empty">{visibleImportSurfaces.length ? 'No source formats match your search. Try a format such as HAR, JMeter, or OpenAPI.' : 'No import sources are available from this controller.'}</div>
              )}
              {!importSurfacesLoading && !importSurfacesError && filteredImportSurfaces.length > 0 && (
                <div className="script-create-table-list script-create-import-table-wrap workspace-table-scroll" tabIndex={0} role="region" aria-label="Import sources">
                  <table className="workspace-data-table script-create-import-table">
                    <thead>
                      <tr>
                        <th scope="col">Format</th>
                        <th scope="col">Source</th>
                        <th scope="col">Accepted &amp; targets</th>
                        <th scope="col" className="workspace-col-actions">Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredImportSurfaces.map(surface => {
                        const guide = resolveImportGuide(surface.launcher)
                        const isReview = surface.category === REVIEW_SOURCE_CATEGORY
                        const topicKey = `import.surface:${surface.id}`
                        const isRowHighlighted = selectedHelpTarget?.key === topicKey
                        const actionLabel = isReview ? 'Review' : 'Open'
                        return (
                          <tr
                            key={surface.id}
                            className={isRowHighlighted ? 'is-inspected' : undefined}
                            data-help-topic={topicKey}
                            onMouseEnter={() => setSelectedHelpTarget({ key: topicKey })}
                          >
                            <td>
                              <span className="script-create-type-badge inline import">{surface.badge}</span>
                            </td>
                            <td className="cell-name">
                              <strong className="script-import-row-title">{surface.title}</strong>
                              <div className="script-import-row-meta">
                                <span>{surface.category}</span>
                                {isReview && <span className="tag-chip use-case">Review only</span>}
                              </div>
                            </td>
                            <td>
                              <div className="script-import-row-extensions" title={guide.extensions}>
                                {guide.extensions}
                              </div>
                              {(surface.protocols?.length || surface.modes?.length) ? (
                                <div className="script-create-template-tags compact">
                                  {surface.protocols?.map(protocol => (
                                    <span key={protocol} className="tag-chip">{protocol}</span>
                                  ))}
                                  {surface.modes?.map(mode => (
                                    <span key={mode.id} className="tag-chip use-case">{mode.label}</span>
                                  ))}
                                </div>
                              ) : null}
                            </td>
                            <td className="workspace-col-actions">
                              <button
                                type="button"
                                className="btn btn-sm btn-secondary"
                                style={{ whiteSpace: 'nowrap' }}
                                aria-label={`${actionLabel} ${surface.title}`}
                                onClick={() => onOpenImportSurface(surface.launcher, defaultImportMode(surface))}
                              >
                                {actionLabel}
                              </button>
                            </td>
                          </tr>
                        )
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          </section>
        )}
      </div>
        </div>
        <WorkspaceCompanionRail
          storagePrefix="apexload.scriptCreate"
          ariaLabel="Script builder help"
          testId="script-create-right-rail"
          panelName="script builder help panel"
          collapsedLabel="Help"
          tabs={[{ id: 'help', label: 'Help' }]}
          activeTab="help"
          detailsSlot={null}
          collapsed={companionRail.collapsed}
          onToggleCollapsed={companionRail.toggleCollapsed}
          helpFocusTrigger={companionRail.helpFocusTrigger}
          defaultHelpTopic={authoringHelpTopic}
          activeHelpTopic={activeHelpTopic}
          onClearHelpTopic={activeHelpTopic ? () => setSelectedHelpTarget(null) : undefined}
          currentHash={typeof window !== 'undefined' ? window.location.hash : ''}
        />
      </div>
    </div>
  )
}
