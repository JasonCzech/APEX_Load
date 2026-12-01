import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { formatImportLimitBytes, IMPORT_MAX_FILE_BYTES, type ImportSizeKind } from '../utils/importSizeLimits'
import LazyLoadBoundary from './LazyLoadBoundary'
import PanelToggle from './ux/PanelToggle'
import TabList from './ux/TabList'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import type { DslCursorContext } from './dslCursorContext'
import type { ScriptDefinition } from '../types/scripts'
import type { ImportReviewedHelpSurface, ImportRightRailTab } from './importRightRailState'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import './SettingsRightRail.css'
import './ImportRightRail.css'

const ScriptContextualHelpPanel = lazy(() => import('./ScriptContextualHelpPanel'))

export type { ImportReviewedHelpSurface, ImportRightRailTab }

interface ImportGuideSpec {
  title: string
  sizeKind: ImportSizeKind
  extensions: string
  targetProtocols: string
  expectedSource: string
  steps: readonly string[]
  pitfalls: readonly string[]
  coverageNotes: readonly string[]
}

const DEFAULT_GUIDE: ImportGuideSpec = {
  title: 'Script Import',
  sizeKind: 'openapi',
  extensions: 'See source dropzone',
  targetProtocols: 'HTTP',
  expectedSource: 'Upload the primary source artifact for the selected importer.',
  steps: [
    'Select or drop your source file or folder.',
    'Review generated actions, parameters, and blockers.',
    'Save a draft and debug one iteration against a controlled target.',
  ],
  pitfalls: [
    'Secret literals are held in protected session storage and must be bound to Shared assets → Secrets or retained carefully before replay.',
  ],
  coverageNotes: [
    'Unrecognized constructs are preserved as review findings rather than silently omitted.',
  ],
}

const IMPORT_GUIDES: Record<string, ImportGuideSpec> = {
  enterprise_archive: {
    title: 'LoadRunner Script Archive',
    sizeKind: 'enterprise_archive',
    extensions: '.zip, .usz, or VuGen folder (.usr)',
    targetProtocols: 'HTTP, SOAP, Database, Network, Browser, Java Vuser',
    expectedSource: 'A complete VuGen ZIP/USZ archive or unpacked folder containing one .usr file, Action/init/end sources, .cfg, and .dat parameter files.',
    steps: [
      'Drop .zip/.usz archives or an entire unpacked VuGen folder (replay outputs like result1/ and *.bak are filtered automatically).',
      'Click Validate Script to classify protocol parity, missing dependencies, and correlations without saving.',
      'Resolve any blockers in Guided Repair, then Save draft and Debug one iteration.',
    ],
    pitfalls: [
      'JMeter .jmx-only .USZ archives, zipped HAR captures, RAML .zip bundles, and replay-log-only .txt archives are flagged with one-click handoffs or clear diagnostics.',
      'Java Vuser archives referencing external JARs/classes require attaching dependencies under Required Files.',
    ],
    coverageNotes: [
      'Executes HTTP, SOAP, Database (Postgres/SQLite), Network, and Browser directly.',
      'External-runner or legacy desktop protocols (SAP GUI, Oracle NCA, RDP, RTE) produce review artifacts safely without execution.',
    ],
  },
  jmeter: {
    title: 'JMeter Test Plan',
    sizeKind: 'jmeter',
    extensions: '.jmx, <jmeterTestPlan> .xml, .zip, or JMeter .usz',
    targetProtocols: 'HTTP, JDBC (Postgres/SQLite), FTP, TCP',
    expectedSource: 'A single .jmx XML test plan or ZIP/USZ bundling Thread Groups, CSV Data Set Config files, and properties.',
    steps: [
      'Drop a .jmx plan or multi-plan .zip/.usz archive.',
      'Choose a timestamp policy if ambiguous date functions are present, then click Inspect & review.',
      'Bind extracted variables or masked secrets, then Save draft.',
    ],
    pitfalls: [
      'Arbitrary Groovy/JSR223 blocks that cannot translate deterministically raise review findings instead of guessing.',
      'Multi-group Thread Plans can generate both reusable scripts and a linked scenario draft.',
    ],
    coverageNotes: [
      'Maps HTTP Samplers, headers, timers, assertions, JSON/Regex extractors, CSV data sources, and Thread Groups.',
    ],
  },
  bruno: {
    title: 'Bruno Collection',
    sizeKind: 'bruno',
    extensions: 'opencollection.yml/yaml folder, bruno.json + .bru files, or .bruno.zip/.zip/.tar.gz',
    targetProtocols: 'Native HTTP (one script per API)',
    expectedSource: 'An OpenCollection YAML folder or classic Bruno folder/archive including environments and request files.',
    steps: [
      'Drop a collection folder or archive on the Source bundle card.',
      'Choose or create a destination script folder, then click Inspect & review.',
      'Acknowledge findings, resolve missing environment variables/secrets, and Save drafts atomically.',
    ],
    pitfalls: [
      'Scripts commit atomically per API into a script folder so scenario composition can mix individual APIs independently.',
    ],
    coverageNotes: [
      'Converts HTTP, GraphQL, gRPC/WebSocket hints, assertions, and pre/post-request script hooks where supported.',
    ],
  },
  traffic_har: {
    title: 'HAR Traffic Capture',
    sizeKind: 'har',
    extensions: '.har or .zip containing 1–2 .har captures',
    targetProtocols: 'HTTP (Standard or Salesforce-aware)',
    expectedSource: 'A single HAR recording, or a baseline + comparison HAR pair for two-capture dynamic token correlation.',
    steps: [
      'Drop one or two .har files (or a .zip holding 1–2 captures).',
      'Click Inspect & review; switch between Salesforce-aware HTTP and Generic HAR in the sticky Stage-2 toolbar if detected.',
      'Apply suggested dynamic token correlations, configure secret bindings, and Save draft.',
    ],
    pitfalls: [
      'HAR captures require a concrete Project workspace (not Unassigned) for protected evidence storage.',
      'Strip unnecessary large binary response bodies in Chrome DevTools if a capture exceeds 300 MB.',
    ],
    coverageNotes: [
      'Supports up to 300 MB per HAR capture (2 captures paired for automated diff correlation).',
    ],
  },
  raml: {
    title: 'RAML / Anypoint',
    sizeKind: 'raml',
    extensions: '.raml, .yaml, .yml, .json, or RAML .zip bundle',
    targetProtocols: 'HTTP / REST',
    expectedSource: 'A standalone RAML 0.8/1.0 spec or Anypoint ZIP bundle with api.raml/root .raml, !include traits/examples, and exchange_modules.',
    steps: [
      'Drop the root .raml file or full Anypoint Exchange .zip bundle.',
      'Click Inspect & review to verify OAuth2 init steps and Anypoint policy hints.',
      'Bind client credentials or base URL overrides and Save draft.',
    ],
    pitfalls: [
      'Multi-file RAML specs using !include or exchange_modules/ must be uploaded as a .zip bundle rather than a lone .raml file.',
    ],
    coverageNotes: [
      'Generates HTTP actions, example payloads, OAuth2 token acquisition in init, and Client ID Enforcement policy warnings.',
    ],
  },
  openapi: {
    title: 'OpenAPI / Swagger',
    sizeKind: 'openapi',
    extensions: '.json, .yaml, .yml',
    targetProtocols: 'HTTP / REST',
    expectedSource: 'An OpenAPI 3.x or Swagger 2.0 specification.',
    steps: [
      'Drop the specification document or create/replace an existing script target.',
      'Review generated operations, correlation hints, and security schemes, then Save draft.',
    ],
    pitfalls: [
      'Verify server base URLs and bind generated {{secret.*}} API keys before debugging.',
    ],
    coverageNotes: [
      'Converts paths, parameters, sample request bodies, and CSV parameter seed columns.',
    ],
  },
  postman: {
    title: 'Postman Collection',
    sizeKind: 'postman',
    extensions: '.postman_collection.json, .json (+ optional environment JSON)',
    targetProtocols: 'HTTP',
    expectedSource: 'Postman Collection v2.1 JSON plus an optional exported environment JSON file.',
    steps: [
      'Upload the collection and optional environment file.',
      'Review assertions, think times, and redacted secrets before saving.',
    ],
    pitfalls: [
      'Environment secrets are converted into protected secret-binding requirements.',
    ],
    coverageNotes: [
      'Preserves folders, request ordering, auth headers, and status assertions.',
    ],
  },
  wsdl: {
    title: 'WSDL / SOAP',
    sizeKind: 'wsdl',
    extensions: '.wsdl, .xml, or .zip bundle with XSDs',
    targetProtocols: 'SOAP / HTTP',
    expectedSource: 'A single .wsdl document or .zip archive containing the root .wsdl and imported .xsd schema files.',
    steps: [
      'Drop the WSDL file or schema bundle and pick SOAP 1.1 or 1.2 if needed.',
      'Inspect generated SOAP envelopes and Save draft.',
    ],
    pitfalls: [
      'External schema imports should be packaged together in a single .zip archive.',
    ],
    coverageNotes: [
      'Emits typed SOAP request envelopes with SOAPAction, namespaces, and fault review items.',
    ],
  },
  sample: {
    title: 'Request / Response Sample',
    sizeKind: 'sample',
    extensions: '.http, .curl, .sh, .txt, .json, .har',
    targetProtocols: 'HTTP, SOAP, or Java over HTTP',
    expectedSource: 'Raw HTTP messages, cURL commands, REST JSON, or Java-over-HTTP base64 payload samples.',
    steps: [
      'Paste text or drop sample files, choose Standard API or Java over HTTP, and name the script.',
      'Expand Advanced runtime & HTTP options only if custom pacing, timeouts, or headers are required.',
      'Click Inspect & review and save.',
    ],
    pitfalls: [
      'Very large captures (> 5 MB) belong in the HAR Traffic importer rather than text sample buffers.',
    ],
    coverageNotes: [
      'Infers correlation extractors when both request and sample response are provided.',
    ],
  },
  devweb: {
    title: 'DevWeb source',
    sizeKind: 'devweb',
    extensions: '.js or .zip',
    targetProtocols: 'HTTP, WebSocket, gRPC unary review',
    expectedSource: 'A DevWeb main.js script or project .zip including scenarios and data CSVs.',
    steps: [
      'Drop main.js or the DevWeb .zip bundle and inspect.',
    ],
    pitfalls: [
      'Custom synchronous JS helpers that are non-deterministic are surfaced as review findings.',
    ],
    coverageNotes: [
      'Translates load.WebRequest, transactions, sleep/think time, and gRPC review scaffolds.',
    ],
  },
  asyncapi: {
    title: 'AsyncAPI / Kafka',
    sizeKind: 'asyncapi',
    extensions: '.json, .yaml, .yml',
    targetProtocols: 'Kafka, JMS Solace',
    expectedSource: 'An AsyncAPI 2.x or 3.x document describing channels, servers, and schemas.',
    steps: [
      'Upload the AsyncAPI spec and configure mock vs live broker mode before saving.',
    ],
    pitfalls: [
      'Multi-protocol AsyncAPI specs may emit multiple scripts with shared credential preparation.',
    ],
    coverageNotes: [
      'Seeds Kafka/JMS produce, consume, and request-reply flows with mock defaults.',
    ],
  },
  k6: {
    title: 'k6 Script',
    sizeKind: 'k6',
    extensions: '.js, .ts',
    targetProtocols: 'HTTP subset',
    expectedSource: 'A k6 JavaScript or TypeScript load test calling k6/http.',
    steps: [
      'Drop the k6 file, inspect the HTTP subset translation, and review unsupported constructs.',
    ],
    pitfalls: [
      'External npm bundles or k6 extensions outside k6/http require manual review.',
    ],
    coverageNotes: [
      'Translates http.get/post/put/patch/del and basic check() status assertions.',
    ],
  },
  recorder_export: {
    title: 'Recorder Export / Playwright',
    sizeKind: 'recorder-export',
    extensions: '.json (Chrome Recorder), .js, .ts (Playwright)',
    targetProtocols: 'Browser (Chromium)',
    expectedSource: 'A Chrome DevTools Recorder JSON export or Playwright test script.',
    steps: [
      'Drop the recording, inspect ranked selectors, and run a 1-VUser replay check if ready.',
    ],
    pitfalls: [
      'Saving as a draft lets you refine brittle selectors in the Visual Editor before full replay.',
    ],
    coverageNotes: [
      'Preserves multi-selector self-heal candidates per browser step.',
    ],
  },
  cloudtest: {
    title: 'Akamai CloudTest',
    sizeKind: 'cloudtest',
    extensions: '.xml or .zip',
    targetProtocols: 'HTTP Clips & Compositions (fixture-gated)',
    expectedSource: 'A dependency-complete CloudTest XML export or ZIP.',
    steps: [
      'Upload the export and inspect each clip and review artifact before saving.',
    ],
    pitfalls: [
      'Unsupported CloudTest timing/track constructs stay review-only until resolved.',
    ],
    coverageNotes: [
      'Maps clip HTTP chains and emits composition drafts.',
    ],
  },
  eventhubs_capture: {
    title: 'Event Hubs Capture',
    sizeKind: 'eventhubs-capture',
    extensions: '.avro',
    targetProtocols: 'Azure Event Hubs (mock by default)',
    expectedSource: 'An Azure Event Hubs Capture Avro binary or Avro data file.',
    steps: [
      'Upload the .avro file and inspect seeded eventhubs_produce actions.',
    ],
    pitfalls: [
      'Bind live Event Hubs connection secrets in Credentials before disabling mock mode.',
    ],
    coverageNotes: [
      'Preserves captured partition keys and event payloads.',
    ],
  },
  broker_config: {
    title: 'Broker Config',
    sizeKind: 'broker-config',
    extensions: '.mqsc, .properties, .txt',
    targetProtocols: 'JMS (Solace / IBM MQ mock)',
    expectedSource: 'An IBM MQ MQSC script or JMS JNDI .properties file.',
    steps: [
      'Upload the config artifact and verify extracted queue/topic destinations.',
    ],
    pitfalls: [
      'Live IBM MQ / Solace connections require governed runner adapters when mock is turned off.',
    ],
    coverageNotes: [
      'Seeds JMS destinations and producer/consumer skeletons from declared broker entities.',
    ],
  },
  oracle_ebusiness_review: {
    title: 'Oracle E-Business / Siebel Review',
    sizeKind: 'oracle',
    extensions: '.txt, .log, .json, .har, .js, .xml, .html',
    targetProtocols: 'Review pack (no executable script created)',
    expectedSource: 'Oracle Web / NCA / Siebel script snippets, logs, or HAR excerpts for compatibility assessment.',
    steps: [
      'Provide source text or supporting log/capture files and click Run Review.',
      'Use the Review issues workspace to decide whether HTTP conversion or external runner bridges apply.',
    ],
    pitfalls: [
      'Oracle NCA binary forms cannot replay natively without an approved desktop runner bridge.',
    ],
    coverageNotes: [
      'Identifies correlation candidates, execution posture, and required evidence safely.',
    ],
  },
}

export interface ImportRightRailProps {
  sourceKey: string
  collapsed: boolean
  onToggleCollapsed: () => void
  activeTab: ImportRightRailTab
  onSelectTab: (tab: ImportRightRailTab) => void
  reviewedScript?: ScriptDefinition | null
  reviewedSurface?: ImportReviewedHelpSurface
}

export default function ImportRightRail({
  sourceKey,
  collapsed,
  onToggleCollapsed,
  activeTab,
  onSelectTab,
  reviewedScript = null,
  reviewedSurface = 'imported-metadata',
}: ImportRightRailProps) {
  const asideRef = useRef<HTMLElement | null>(null)
  const [focusedConfigPath, setFocusedConfigPath] = useState<string | null>(null)
  const viewportMaxHeightRef = useViewportMaxHeight({
    maxHeightProperty: '--settings-right-rail-max-height',
    minWidthPx: 1321,
  })
  const setAsideRef = useCallback((node: HTMLElement | null) => {
    asideRef.current = node
    viewportMaxHeightRef(node)
  }, [viewportMaxHeightRef])
  const guide = IMPORT_GUIDES[sourceKey] ?? DEFAULT_GUIDE
  const maxLimitLabel = formatImportLimitBytes(IMPORT_MAX_FILE_BYTES[guide.sizeKind])

  useEffect(() => {
    setFocusedConfigPath(null)
  }, [sourceKey, reviewedScript])

  useEffect(() => {
    if (collapsed) return
    const host = asideRef.current?.closest('.scripts-import-layout')
    if (!host) return
    const handleFocusIn = (event: Event) => {
      const target = event.target
      if (!(target instanceof Element)) return
      const holder = target.closest<HTMLElement>('[data-dsl-field]')
      const rawField = holder?.dataset.dslField?.trim()
      if (!rawField || !rawField.startsWith('config.')) return
      setFocusedConfigPath(rawField)
    }
    host.addEventListener('focusin', handleFocusIn)
    return () => host.removeEventListener('focusin', handleFocusIn)
  }, [collapsed, sourceKey])

  const focusedDslCursorContext = useMemo<DslCursorContext | null>(() => {
    if (!focusedConfigPath) return null
    const segments = focusedConfigPath.replace(/^config\./, '').split('.').filter(Boolean)
    return {
      jsonPath: ['config', ...segments],
      propertyKey: segments[segments.length - 1] ?? null,
      stringValue: null,
      templateToken: null,
      scope: 'config',
      configPath: focusedConfigPath,
      actionTypeHint: null,
      actionFieldPath: null,
      contextKey: focusedConfigPath,
    }
  }, [focusedConfigPath])

  if (collapsed) {
    return (
      <PanelToggle
        id="scripts-import-right-rail-restore"
        className="ux-panel-rail settings-right-rail-restore import-right-rail-restore"
        side="end"
        expanded={false}
        iconOnly={false}
        panelName="Import companion"
        collapsedLabel="Import help"
        controls="scripts-import-right-rail"
        onToggle={onToggleCollapsed}
      />
    )
  }

  return (
    <aside
      ref={setAsideRef}
      id="scripts-import-right-rail"
      className="ux-panel-rail settings-right-rail import-right-rail"
      aria-label="Import companion"
    >
      <div className="settings-right-rail-header">
        <TabList
          className="settings-right-rail-tabs ux-underline-tabs"
          aria-label="Import companion sections"
        >
          <button
            id="import-right-rail-tab-help"
            type="button"
            role="tab"
            className="settings-right-rail-tab ux-underline-tab"
            aria-selected={activeTab === 'help'}
            aria-controls="import-right-rail-panel-help"
            tabIndex={activeTab === 'help' ? 0 : -1}
            onClick={() => onSelectTab('help')}
          >
            Help
          </button>
          <button
            id="import-right-rail-tab-coverage"
            type="button"
            role="tab"
            className="settings-right-rail-tab ux-underline-tab"
            aria-selected={activeTab === 'coverage'}
            aria-controls="import-right-rail-panel-coverage"
            tabIndex={activeTab === 'coverage' ? 0 : -1}
            onClick={() => onSelectTab('coverage')}
          >
            Coverage &amp; limits
          </button>
        </TabList>
        <PanelToggle
          side="end"
          expanded
          panelName="Import companion"
          controls="scripts-import-right-rail"
          onToggle={onToggleCollapsed}
        />
      </div>

      <section
        id="import-right-rail-panel-help"
        role="tabpanel"
        aria-labelledby="import-right-rail-tab-help"
        hidden={activeTab !== 'help'}
      >
        <div className="settings-right-rail-panel-body">
          <article className="settings-companion-card">
            <header className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Active importer</h3>
                <strong>{guide.title}</strong>
              </div>
            </header>
            <p>{guide.expectedSource}</p>
            <h4>Workflow</h4>
            <ol className="import-right-rail-list">
              {guide.steps.map(step => <li key={step}>{step}</li>)}
            </ol>
            <h4>Watch out for</h4>
            <ul className="import-right-rail-list">
              {guide.pitfalls.map(pitfall => <li key={pitfall}>{pitfall}</li>)}
            </ul>
            <div className="settings-help-subsection">
              <h4>Documentation</h4>
              <div className="settings-companion-links">
                <a className="related-link" href={preserveWorkspaceScopeHref(sourceKey === 'enterprise_archive' ? '#/docs?guide=user-guide&article=lr-web' : '#/docs?guide=user-guide&article=imports', typeof window !== 'undefined' ? window.location.hash : '')}>
                  {sourceKey === 'enterprise_archive' ? 'LoadRunner import guide' : 'Script authoring & import guide'}
                </a>
                <a className="related-link" href={preserveWorkspaceScopeHref('#/shared-assets?section=secrets', typeof window !== 'undefined' ? window.location.hash : '')}>
                  Shared assets → Secrets
                </a>
              </div>
            </div>
          </article>

          {(reviewedScript || focusedDslCursorContext) && (
            <LazyLoadBoundary title="The import contextual help panel could not be loaded.">
              <Suspense fallback={null}>
                <ScriptContextualHelpPanel
                  surface={focusedDslCursorContext ? 'source' : reviewedSurface}
                  script={reviewedScript ?? { protocol: 'http', actions: [] }}
                  dslCursorContext={focusedDslCursorContext}
                  onClearFieldSelection={focusedDslCursorContext ? () => setFocusedConfigPath(null) : undefined}
                />
              </Suspense>
            </LazyLoadBoundary>
          )}
        </div>
      </section>

      <section
        id="import-right-rail-panel-coverage"
        role="tabpanel"
        aria-labelledby="import-right-rail-tab-coverage"
        hidden={activeTab !== 'coverage'}
      >
        <div className="settings-right-rail-panel-body">
          <article className="settings-companion-card">
            <header className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Limits &amp; compatibility</h3>
                <strong>{guide.title}</strong>
              </div>
            </header>
            <dl className="import-right-rail-facts">
              <div><dt>Max upload</dt><dd>{maxLimitLabel}</dd></div>
              <div><dt>Accepted</dt><dd>{guide.extensions}</dd></div>
              <div><dt>Targets</dt><dd>{guide.targetProtocols}</dd></div>
            </dl>
            <h4>Coverage notes</h4>
            <ul className="import-right-rail-list">
              {guide.coverageNotes.map(note => <li key={note}>{note}</li>)}
            </ul>
          </article>
        </div>
      </section>
    </aside>
  )
}
