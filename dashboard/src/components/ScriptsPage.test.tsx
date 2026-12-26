import { authoringFixture, savedAuthoringFixture } from '../test/scriptAuthoringFixtures'
// @vitest-environment jsdom

import { act, useState } from 'react'
import { createRoot, Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError } from '../hooks/apiClient'
import { useActiveTopbarContribution } from '../hooks/TopbarContributionProvider'
import { TopbarContributionProvider } from '../hooks/TopbarContributionRoot'
import ScriptsPage from './ScriptsPage'
import ScriptCreateOptions from './ScriptCreateOptions'
import {
  beginScriptSecretStatusRequest,
  isLatestScriptSecretStatusRequest,
} from './scriptSecretStatusRequest'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const apiMock = {
  // The authoring surface now renders a destination-folder control.
  listFolders: vi.fn(() => Promise.resolve({ folders: [], count: 0 })),
  listScripts: vi.fn(),
  getScript: vi.fn(),
  getScriptAuthoring: vi.fn(),
  getScriptSecretStatus: vi.fn(),
  getProjectSecretStatuses: vi.fn(),
  getApplicationSecretStatuses: vi.fn(),
  getProjectSecretUsage: vi.fn(),
  listProjectSecrets: vi.fn(),
  createProjectSecrets: vi.fn(),
  rebindScriptSecretReference: vi.fn(),
  updateScript: vi.fn(),
  cloneScriptDraft: vi.fn(),
  applySecretBindings: vi.fn(),
  migrateImportSecrets: vi.fn(),
  discardImportSecretSession: vi.fn(),
  deleteScript: vi.fn(),
  moveScript: vi.fn(),
  listTests: vi.fn(),
  listAuthoringTemplates: vi.fn(),
  listAuthoringComponents: vi.fn(),
  listAuthoringCapabilities: vi.fn(),
  listAuthoringSessions: vi.fn(),
  approveAuthoringSession: vi.fn(),
  deleteAuthoringSession: vi.fn(),
  previewAuthoringCorrelation: vi.fn(),
  getAuthEffectiveAccess: vi.fn(),
  getSystemSettings: vi.fn(),
}

const libraryApiMock = {
  listRemotes: vi.fn(),
  localCatalog: vi.fn(),
  remoteCatalog: vi.fn(),
  pullRemoteItem: vi.fn(),
  pushLocalItem: vi.fn(),
  compareItems: vi.fn(),
}

const projectState = {
  activeProject: { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' },
}
let publishLateEnterpriseSave: (() => void) | null = null
// Scripts the mock archive review heard were saved from the editor.
let archiveDraftSaves: string[] = []

// The api object the page sees; a test swaps it to stand for a new one, as
// pairing the Recording Agent produces.
let currentApi: typeof apiMock = apiMock

vi.mock('../hooks/useApi', () => ({
  useApi: () => currentApi,
}))

vi.mock('../hooks/api/useLibraryApi', () => ({
  useLibraryApi: () => libraryApiMock,
}))

vi.mock('../hooks/useProject', () => ({
  useProject: () => projectState,
}))

vi.mock('./ScriptEditor', () => ({
  default: ({ initialScript, initialAuthoring, initialRetainedDraft, initialRetainedJsonText, initialRetainedNeedsReview, initialRetainedCreatedSecretNames, secretStatusRevision, initiallyDirty, scriptId, onSave, onClose, returnTarget, initialFocusedDataSourceName, initialFocusedParameterName, initialFocusRequest }: { initialFocusedDataSourceName?: string | null, initialFocusedParameterName?: string | null, initialFocusRequest?: number, initialScript?: { name?: string; actions?: unknown[] }, initialAuthoring?: { etag?: string } | null, initialRetainedDraft?: unknown, initialRetainedJsonText?: string, initialRetainedNeedsReview?: boolean, initialRetainedCreatedSecretNames?: string[], secretStatusRevision?: number, initiallyDirty?: boolean, scriptId?: string | null, onSave?: (script: { id: string; name: string; script?: unknown }, options?: { laterEdits?: boolean; configureSecrets?: boolean; keepAuthoringOpen?: boolean; retainedDraft?: unknown; retainedJsonText?: string; retainedCreatedSecretNames?: string[] }) => void, onClose?: () => void, returnTarget?: { label: string; retainedGuardIds?: readonly string[]; onReturn: () => void } | null }) => (
    <div data-testid="script-editor" data-focus-dataset={initialFocusedDataSourceName || ''} data-focus-parameter={initialFocusedParameterName || ''} data-focus-request={String(initialFocusRequest ?? '')} data-retained-guards={returnTarget?.retainedGuardIds?.join(',') ?? ''} data-authoring-etag={initialAuthoring?.etag || ''} data-secret-rev={String(secretStatusRevision ?? 0)} data-actions={JSON.stringify(initialScript?.actions || [])} data-retained-draft={initialRetainedDraft ? JSON.stringify(initialRetainedDraft) : ''} data-retained-json={initialRetainedJsonText ?? ''} data-retained-needs-review={String(Boolean(initialRetainedNeedsReview))} data-retained-created-secrets={(initialRetainedCreatedSecretNames || []).join(',')}>
      {returnTarget && <button onClick={returnTarget.onReturn}>{returnTarget.label}</button>}
      {/* Save changes in the prompt on the way back: the editor saves, then the return goes ahead. */}
      {returnTarget && <button onClick={() => { onSave?.({ id: 'saved-script-1', name: initialScript?.name || 'Saved Script' }); returnTarget.onReturn() }}>mock-return-after-saving</button>}
      <button onClick={() => onSave?.({ id: 'saved-script-1', name: initialScript?.name || 'Saved Script' }, { laterEdits: true, retainedDraft: { name: 'Late changes', version: '1.0', protocol: 'http', config: { base_url: '' }, actions: [] } })}>mock-edited-while-saving</button>
      <button onClick={() => onSave?.({ id: 'saved-script-1', name: initialScript?.name || 'Saved Script', script: { name: initialScript?.name || 'Saved Script', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }] } }, { configureSecrets: true, laterEdits: true, retainedDraft: { name: initialScript?.name || 'Saved Script', version: '1.0.0', protocol: 'http', config: { base_url: '' }, description: 'Edited during save', actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }] }, retainedCreatedSecretNames: ['LATE_SECRET'] })}>mock-secrets-with-later-edits</button>
      <button onClick={() => onSave?.({ id: 'saved-script-1', name: initialScript?.name || 'Saved Script', script: { name: initialScript?.name || 'Saved Script', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }] } }, { configureSecrets: true, laterEdits: true, retainedDraft: { name: initialScript?.name || 'Saved Script', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }] }, retainedJsonText: '{"unapplied":', retainedCreatedSecretNames: ['JSON_SECRET'] })}>mock-secrets-with-retained-json</button>
      <button onClick={() => onSave?.({ id: initialScript?.name === 'Second Converted Draft' ? 'saved-script-2' : 'saved-script-1', name: initialScript?.name || 'Saved Script', script: { name: initialScript?.name || 'Saved Script', version: '1.0.0', protocol: 'http', config: { base_url: '' }, actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }] } }, { configureSecrets: true })}>mock-secrets-after-saving</button>
      <span>editor:{initialScript?.name || 'blank'}</span>
      <span>script-id:{scriptId || 'none'}</span>
      <span>initially-dirty:{initiallyDirty ? 'yes' : 'no'}</span>
      <button onClick={() => onSave?.({ id: 'saved-script-1', name: initialScript?.name || 'Saved Script' })}>mock-save</button>
      {/* A guided repair, or Save and debug: the editor goes on with the saved script. */}
      <button onClick={() => onSave?.({ id: 'saved-script-1', name: initialScript?.name || 'Saved Script' }, { keepAuthoringOpen: true })}>mock-save-keep-open</button>
      <button onClick={onClose}>mock-close</button>
    </div>
  ),
}))

vi.mock('./EnterpriseArchiveImport', () => ({
  default: ({ onImported, onEdit, onClose }: { onImported?: (result: { scripts: Array<{ id: string; name: string; protocol: string; script?: { name: string; version: string; protocol: string; config: { base_url: string }; actions: unknown[] } }>; scenario?: { name?: string } | null; stayInImportReview?: boolean }) => void, onEdit?: (script: { name: string; version: string; protocol: string; config: { base_url: string }; actions: unknown[] }, focus?: { targetSection?: string }, onSaved?: (saved: { id: string }) => void) => void, onClose?: () => void }) => {
    publishLateEnterpriseSave = () => onImported?.({
      scripts: [{
        id: 'imported-script-late',
        name: 'Late Enterprise Save',
        protocol: 'http',
      }],
      stayInImportReview: true,
    })
    return <div data-testid="enterprise-archive-import">
      <input aria-label="mock-enterprise-archive-state" defaultValue="converted-review" />
      <button onClick={() => onImported?.({
        scripts: [{
          id: 'imported-script-partial',
          name: 'Saved Enterprise Lane',
          protocol: 'http',
        }],
        stayInImportReview: true,
      })}>mock-enterprise-archive-refresh-only-save</button>
      <button onClick={() => onImported?.({
        scripts: [{
          id: 'imported-script-1',
          name: 'Imported Enterprise Script Archive',
          protocol: 'http',
          script: {
            name: 'Imported Enterprise Script Archive',
            version: '1.0.0',
            protocol: 'http',
            config: { base_url: 'https://import.example.com' },
            actions: [],
          },
        }],
      })}>mock-enterprise-archive-save</button>
      <button onClick={() => onEdit?.({
        name: 'Converted Enterprise Script Archive Draft',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://import.example.com' },
        actions: [],
      }, { targetSection: 'runtime' })}>mock-enterprise-archive-review-option</button>
      <button onClick={() => onEdit?.({
        name: 'Converted Enterprise Script Archive Draft',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://import.example.com' },
        actions: [],
      }, undefined, saved => { archiveDraftSaves.push(saved.id) })}>mock-enterprise-archive-open-tracked</button>
      <button onClick={() => onEdit?.({
        name: 'Second Converted Draft',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://import.example.com' },
        actions: [],
      }, undefined, saved => { archiveDraftSaves.push(saved.id) })}>mock-enterprise-archive-open-second-tracked</button>
      <button onClick={onClose}>mock-enterprise-archive-close</button>
    </div>
  },
}))

vi.mock('./JMeterImport', () => ({
  default: ({ onEdit, onImported, onClose }: { onEdit?: (script: { name: string, version: string, protocol: string, config: { base_url: string }, actions: unknown[] }) => void, onImported?: (result: { scripts: Array<{ id: string; name: string; protocol: string; script?: { name: string; version: string; protocol: string; config: { base_url: string }; actions: unknown[] } }>; scenario?: { name?: string } | null }) => void, onClose?: () => void }) => (
    <div data-testid="jmeter-import">
      <button onClick={() => onEdit?.({
        name: 'JMeter Draft',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://jmeter.example.com' },
        actions: [],
      })}
      >mock-jmeter-edit</button>
      <button onClick={() => onImported?.({
        scripts: [
          {
            id: 'jmeter-script-1',
            name: 'Auth Users',
            protocol: 'http',
            script: {
              name: 'Auth Users',
              version: '1.0.0',
              protocol: 'http',
              config: { base_url: 'https://jmeter.example.com' },
              actions: [],
            },
          },
          {
            id: 'jmeter-script-2',
            name: 'Checkout Users',
            protocol: 'http',
          },
        ],
        scenario: { name: 'Imported JMeter Scenario' },
      })}
      >mock-jmeter-save</button>
      <button onClick={onClose}>mock-jmeter-close</button>
    </div>
  ),
}))

vi.mock('./RecordingStudio', () => ({
  default: ({ method, onMethodChange, sessionId, onSessionChange, hidden, onEdit, onImported }: {
    method?: string
    onMethodChange?: (method: 'browser' | 'proxy' | 'device', choice: { byUser: boolean }) => void
    sessionId?: string | null
    onSessionChange?: (sessionId: string | null) => void
    hidden?: boolean
    onEdit?: (script: { name: string; version: string; protocol: string; config: { base_url: string }; actions: unknown[] }) => void
    onImported?: (result: { scripts: Array<{ id: string; name: string; protocol: string }> }) => void
  }) => (
    <div data-testid="recording-studio" data-hidden={String(Boolean(hidden))} data-session-id={sessionId || ''}>
      recording-studio:{method}:{sessionId || 'none'}
      <input aria-label="mock-recording-studio-state" defaultValue="live-review" />
      <button onClick={() => onMethodChange?.('proxy', { byUser: true })}>mock-record-proxy</button>
      <button onClick={() => onMethodChange?.('device', { byUser: true })}>mock-record-device</button>
      <button onClick={() => onMethodChange?.('browser', { byUser: false })}>mock-fallback-browser</button>
      <button onClick={() => onSessionChange?.('brec-42')}>mock-session-open</button>
      <button onClick={() => onSessionChange?.(null)}>mock-session-clear</button>
      <button onClick={() => onEdit?.({ name: 'Recorded Draft', version: '1.0.0', protocol: 'http', config: { base_url: 'https://shop.example.com' }, actions: [] })}>mock-recording-edit</button>
      <button onClick={() => onImported?.({ scripts: [{ id: 'saved-rec-1', name: 'Recorded Saved', protocol: 'http' }] })}>mock-recording-imported</button>
    </div>
  ),
}))

vi.mock('./SampleScriptImport', () => ({
  default: ({ onEdit, preset }: { onEdit?: (script: { name: string, version: string, protocol: string, config: { base_url: string }, actions: unknown[] }) => void, preset?: string }) => (
    <div data-testid="sample-import">
      <span>sample-import:{preset || 'default'}</span>
      <input aria-label="mock-sample-state" defaultValue="pasted-sample" />
      <button onClick={() => onEdit?.({
        name: 'Sample Draft',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://api.example.com' },
        actions: [],
      })}
      >mock-sample-edit</button>
    </div>
  ),
}))

vi.mock('./ProtocolAssetImport', () => ({
  default: function MockProtocolAssetImport({ kind, onEdit }: { kind: string, onEdit?: (script: { name: string, version: string, protocol: string, config: { base_url: string }, actions: unknown[] }, focus?: unknown, onDraftSaved?: (saved: { id: string }) => void) => void }) {
    // The review's record of a save made in the editor it opened.
    const [savedId, setSavedId] = useState('')
    return (
      <div data-testid={`protocol-import-${kind}`}>
        <span>protocol-import:{kind}</span>
        <span>protocol-review-saved:{savedId || 'none'}</span>
        <button onClick={() => onEdit?.({
          name: `${kind.toUpperCase()} Draft`,
          version: '1.0.0',
          protocol: kind === 'wsdl' ? 'soap' : 'http',
          config: { base_url: `https://${kind}.example.com` },
          actions: [],
        }, undefined, saved => setSavedId(saved.id))}
        >mock-{kind}-edit</button>
      </div>
    )
  },
}))

vi.mock('./OracleEBusinessReviewImport', () => ({
  default: () => <div data-testid="oracle-ebusiness-review">oracle-review</div>,
}))

vi.mock('./BrunoImport', () => ({
  default: ({ onEdit }: { onEdit?: (script: { name: string, version: string, protocol: string, config: { base_url: string }, actions: unknown[] }) => void }) => (
    <div data-testid="bruno-import">
      <input aria-label="mock-bruno-state" defaultValue="reviewed-collection" />
      <button onClick={() => onEdit?.({
        name: 'Bruno Draft',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://bruno.example.com' },
        actions: [],
      })}
      >mock-bruno-edit</button>
    </div>
  ),
}))

function TopbarContributionHarness() {
  const contribution = useActiveTopbarContribution()
  return (
    <div data-testid="topbar-contribution">
      {contribution?.titleNode || contribution?.title}
      {contribution?.controls}
    </div>
  )
}

const importSurfaces = [
  surface('openapi', 'OpenAPI / Swagger', 'OpenAPI', 'Contracts & collections', 10, 'openapi', 'Generate HTTP scripts from OpenAPI 3.x or Swagger 2.0 contracts.'),
  surface('bruno', 'Bruno Collection', 'Bruno', 'Contracts & collections', 15, 'bruno', 'Preserve and execute Bruno collections without translating source behavior.'),
  surface('postman', 'Postman Collection', 'Postman', 'Contracts & collections', 20, 'postman', 'Convert Postman collections and environments into script drafts.'),
  surface('wsdl', 'WSDL / SOAP', 'WSDL', 'Contracts & collections', 30, 'wsdl', 'Import SOAP services and operations from WSDL.'),
  surface('asyncapi', 'AsyncAPI', 'AsyncAPI', 'Contracts & collections', 40, 'asyncapi', 'Model event-driven flows from AsyncAPI contracts.'),
  surface('raml', 'RAML / Anypoint', 'RAML', 'Contracts & collections', 50, 'raml', 'Import RAML contracts from Anypoint-style API specs.'),
  surface('traffic_har', 'HAR Traffic', 'HAR', 'Traffic & samples', 10, 'traffic_har', 'Convert captured browser/API traffic; auto-detects Salesforce and Agentforce.', [
    { id: 'auto_detect', label: 'Auto-detect', description: 'Detect Salesforce and generate native drafts when present.', default: true },
    { id: 'force_generic', label: 'Force Generic HAR', description: 'Return the raw deterministic HAR script.', default: false },
  ]),
  surface('recorder_export', 'Recorder Export / Playwright Codegen', 'Recorder', 'Traffic & samples', 20, 'recorder_export', 'Import browser recorder exports and Playwright codegen captures.'),
  surface('sample', 'Request / Response Sample', 'Sample', 'Traffic & samples', 30, 'sample', 'Build from raw HTTP, curl, HAR, REST JSON, SOAP-shaped samples, or Java over HTTP payloads.', [
    { id: 'standard_api', label: 'Standard API', description: 'Use the normal sample converter.', default: true },
    { id: 'java_http', label: 'Java over HTTP', description: 'Promote samples into java_http drafts.', default: false },
  ]),
  surface('enterprise_archive', 'Import Loadrunner Script Archive', 'Archive', 'Legacy & tool exports', 10, 'enterprise_archive', 'Convert LoadRunner enterprise script archives.'),
  surface('jmeter', 'Import JMeter', 'JMeter', 'Legacy & tool exports', 20, 'jmeter', 'Convert JMeter plans into deterministic script drafts.'),
  surface('devweb', 'DevWeb Source', 'DevWeb', 'Legacy & tool exports', 30, 'devweb', 'Convert DevWeb source projects.'),
  surface('k6', 'k6 Script', 'k6', 'Legacy & tool exports', 40, 'k6', 'Convert k6 JavaScript scripts into Apex Load drafts.'),
  surface('eventhubs_capture', 'Event Hubs Capture', 'Event Hubs', 'Messaging & cloud artifacts', 10, 'eventhubs_capture', 'Import Event Hubs capture metadata and payload examples.'),
  surface('broker_config', 'Broker Config', 'Broker', 'Messaging & cloud artifacts', 20, 'broker_config', 'Import messaging broker configuration for JMS/Kafka style drafts.'),
  surface('oracle_ebusiness_review', 'Oracle E-Business / Siebel Review', 'Review', 'Reviews', 10, 'oracle_ebusiness_review', 'Review Oracle E-Business and Siebel assets before script authoring.'),
]

function surface(
  id: string,
  title: string,
  badge: string,
  category: string,
  order: number,
  launcher: string,
  description: string,
  modes: Array<{ id: string; label: string; description: string; default: boolean }> = [],
) {
  return {
    id,
    title,
    description,
    badge,
    category,
    order,
    launcher,
    visible: true,
    modes,
  }
}

// Library health badges show an icon and a number; their accessible names carry the words.
const healthLabels = (root: Element | null | undefined) => Array.from(root?.querySelectorAll('.script-health-badge') || []).map(badge => badge.getAttribute('aria-label') || '').join(' | ')

describe('ScriptsPage', () => {
  let container: HTMLDivElement
  let root: Root

  it('distinguishes a failed catalog load from an empty library', async () => {
    apiMock.listScripts.mockRejectedValueOnce(new Error('Catalog temporarily unavailable'))
    await act(async () => root.render(<ScriptsPage />))
    await flushPromises()
    expect(container.textContent).toContain('Scripts unavailable. Use Refresh to retry.')
    expect(container.textContent).not.toContain('No scripts yet.')
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Refresh')?.click() })
    await flushPromises()
    expect(apiMock.listScripts).toHaveBeenCalledTimes(2)
    expect(container.textContent).not.toContain('Scripts unavailable. Use Refresh to retry.')
    expect(container.textContent).not.toContain('Catalog temporarily unavailable')
  })

  it('orders automatic and retry secret checks through one per-script token', async () => {
    const tokens = new Map<string, number>()
    const automatic = deferred<'stale automatic'>()
    const retry = deferred<'ready retry'>()
    let visibleStatus = ''

    const automaticToken = beginScriptSecretStatusRequest(tokens, 'script-1')
    const automaticApply = automatic.promise.then(status => {
      if (isLatestScriptSecretStatusRequest(tokens, 'script-1', automaticToken)) visibleStatus = status
    })
    const retryToken = beginScriptSecretStatusRequest(tokens, 'script-1')
    const retryApply = retry.promise.then(status => {
      if (isLatestScriptSecretStatusRequest(tokens, 'script-1', retryToken)) visibleStatus = status
    })

    retry.resolve('ready retry')
    await retryApply
    automatic.resolve('stale automatic')
    await automaticApply

    expect(visibleStatus).toBe('ready retry')
  })

  beforeEach(() => {
    sessionStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    projectState.activeProject = { id: 'project-1', name: 'Checkout', created_at: '', updated_at: '' }

    apiMock.listScripts.mockResolvedValue({
      scripts: [
        {
          id: 'script-1',
          name: 'Existing Script',
          protocol: 'http',
          version: '1.0.0',
          project_id: 'project-1',
          created_at: '2026-05-12T20:00:00Z',
          scenario_count: 0,
          associated_releases: [],
          scenario_run_releases: [],
          last_run_at: '',
          authoring_health: {
            score: 72,
            status: 'needs_review',
            inputs: [
              { key: 'warnings', status: 'warning', count: 1, summary: 'Validation warnings need review before promotion.' },
            ],
          },
        },
      ],
    })
    apiMock.getScript.mockResolvedValue({ script: null })
    apiMock.getScriptAuthoring.mockImplementation(async (id: string, projectId?: string) => {
      await Promise.resolve()
      const result = apiMock.getScript.mock.results[apiMock.getScript.mock.results.length - 1]?.value
      return authoringFixture((await result)?.script || { name: 'Existing Script' }, id, projectId)
    })
    apiMock.getScriptSecretStatus.mockResolvedValue({
      script_id: 'script-1',
      project_id: 'project-1',
      required: [],
      configured: [],
      missing: [],
      secrets: [],
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
    })
    apiMock.cloneScriptDraft.mockResolvedValue({
      script: {
        name: 'Existing Script (Copy)',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://existing.example.com' },
        actions: [],
      },
      secret_binding_requirements: [],
    })
    apiMock.getProjectSecretStatuses.mockResolvedValue({
      project_id: 'project-1',
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: true,
      },
      secrets: [],
    })
    apiMock.getProjectSecretUsage.mockResolvedValue({
      project_id: 'project-1',
      name: 'LOGIN_TOKEN',
      usage_revision: 'usage-revision-1',
      consumer_count: 1,
      reference_count: 1,
      consumers: [{ script_id: 'script-1', script_name: 'Existing Script', reference_count: 1 }],
      count: 1,
      limit: 50,
      offset: 0,
    })
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      provider: 'encrypted_database',
      writable: true,
      secrets: [],
      count: 0,
    })
    apiMock.createProjectSecrets.mockResolvedValue({ project_id: 'project-1', secrets: [], count: 0 })
    apiMock.rebindScriptSecretReference.mockResolvedValue({ script: null, changed_locations: [], changed_count: 0 })
    apiMock.updateScript.mockResolvedValue(scriptRecord('script-1', 'Existing Script', 'project-1'))
    apiMock.applySecretBindings.mockResolvedValue({ script: null, secret_binding_requirements: [] })
    apiMock.migrateImportSecrets.mockResolvedValue({ project_id: 'project-1', secrets: [], count: 0 })
    apiMock.deleteScript.mockResolvedValue({})
    apiMock.listTests.mockResolvedValue({ tests: [] })
    apiMock.listAuthoringTemplates.mockResolvedValue({ templates: [], count: 0 })
    apiMock.listAuthoringComponents.mockResolvedValue({ components: [], count: 0 })
    apiMock.listAuthoringCapabilities.mockResolvedValue({
      sources: [],
      source_map: {},
      import_surfaces: importSurfaces,
    })
    apiMock.listAuthoringSessions.mockResolvedValue({ sessions: [], count: 0 })
    apiMock.approveAuthoringSession.mockResolvedValue({
      session: { id: 'session-1', name: 'Migrated checkout review', status: 'approved' },
      script: { id: 'approved-script-1', name: 'Approved Script', protocol: 'http', version: '1.0.0', created_at: '2026-05-18T00:00:00Z' },
      authoring_health: { score: 100, status: 'ready', inputs: [] },
    })
    apiMock.deleteAuthoringSession.mockResolvedValue({ deleted: 'session-1' })
    apiMock.previewAuthoringCorrelation.mockResolvedValue({
      session_id: 'session-1',
      applied: false,
      extractor: { name: 'correlated_value', source: 'body', type: 'jsonpath', expression: '$.token' },
      changes: [{ kind: 'extractor_added', path: 'actions[0].extractors' }],
      authoring_health: { score: 100, status: 'ready', inputs: [] },
    })
    libraryApiMock.listRemotes.mockResolvedValue({ remotes: [], count: 0 })
    libraryApiMock.localCatalog.mockResolvedValue({ items: [], count: 0 })
    libraryApiMock.remoteCatalog.mockResolvedValue({ catalog: { items: [], count: 0 } })
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: false,
      authenticated: false,
      resources: [
        {
          id: 'scripts_and_imports',
          name: 'Scripts, Imports, and Replay',
          description: '',
          operations: [{ id: 'manage_scripts', label: 'Manage scripts', allowed: true }],
        },
      ],
    })
    apiMock.getSystemSettings.mockResolvedValue({
      script_imports: { allow_source_secret_migration: false },
    })
    window.localStorage.removeItem('apexload.settings.focusSection')
    window.localStorage.removeItem('apexload.settings.projectSubsection')
    window.localStorage.removeItem('apexload.settings.projectId')
    window.localStorage.removeItem('apexload.recordingMethod')
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
    vi.clearAllMocks()
    publishLateEnterpriseSave = null
    window.localStorage.removeItem('apexload.settings.focusSection')
    window.localStorage.removeItem('apexload.settings.projectSubsection')
    window.localStorage.removeItem('apexload.settings.projectId')
    window.localStorage.removeItem('apexload.recordingMethod')
  })

  it('opens the script-scoped bindings dialog from library health without navigating away', async () => {
    apiMock.getScriptAuthoring.mockResolvedValueOnce(authoringFixture({ name: 'Existing Script', actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }] }))
    apiMock.listScripts.mockResolvedValueOnce({
      scripts: [{
        ...scriptRecord('script-1', 'Existing Script', 'project-1'),
        script: {
          name: 'Existing Script', version: '1.0.0', protocol: 'http', config: { base_url: '' },
          actions: [{ name: 'Login', type: 'GET', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
        },
      }],
      count: 1,
    })
    apiMock.getProjectSecretStatuses.mockResolvedValueOnce({
      project_id: 'project-1',
      secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: false,
      },
    })
    const onNavigate = vi.fn()

    await act(async () => {
      root.render(<ScriptsPage onNavigate={onNavigate} />)
    })
    await flushPromises()
    await flushPromises()

    await act(async () => {
      container.querySelector('.script-row-toggle')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const rail = container.querySelector('[data-testid="script-library-right-rail"]')!
    const configureButton = Array.from(rail.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent?.trim() === 'Configure secrets')
    expect(configureButton).toBeDefined()
    await act(async () => {
      configureButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]')
    expect(dialog?.textContent).toContain('Secret bindings · Existing Script')
    expect(dialog?.textContent).toContain('LOGIN_TOKEN')
    expect(onNavigate).not.toHaveBeenCalled()
    expect(window.localStorage.getItem('apexload.settings.focusSection')).toBeNull()
    expect(window.localStorage.getItem('apexload.settings.projectSubsection')).toBeNull()
    expect(window.localStorage.getItem('apexload.settings.projectId')).toBeNull()
  })

  it('loads script secret readiness through one project-scoped batch', async () => {
    const scripts = Array.from({ length: 20 }, (_, index) => ({
      ...scriptRecord(`script-${index + 1}`, `Script ${index + 1}`, 'project-1'),
      script: {
        name: `Script ${index + 1}`,
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: '' },
        actions: [{ name: 'Call', type: 'http', target: '/', headers: { Authorization: `Bearer {{secret.TOKEN_${index + 1}}}` } }],
      },
    }))
    apiMock.listScripts.mockResolvedValueOnce({ scripts, count: scripts.length })
    apiMock.getProjectSecretStatuses.mockResolvedValueOnce({
      project_id: 'project-1',
      secrets: Array.from({ length: 20 }, (_, index) => ({ name: `TOKEN_${index + 1}`, configured: index === 0 })),
      capabilities: { provider: 'encrypted_database', writable: true },
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledTimes(1)
    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith(
      'project-1',
      Array.from({ length: 20 }, (_, index) => `TOKEN_${index + 1}`).sort(),
    )
    const readyRow = Array.from(container.querySelectorAll('tr')).find(row => row.textContent?.includes('Script 1'))
    const stillPendingRow = Array.from(container.querySelectorAll('tr')).find(row => row.textContent?.includes('Script 2'))
    expect(healthLabels(readyRow)).not.toContain('Checking secrets')
    expect(healthLabels(stillPendingRow)).toContain('View 1 missing secret detail')
  })

  it('checks assigned scripts against their application before the project', async () => {
    const assigned = {
      ...scriptRecord('script-app', 'Application Script', 'project-1'),
      library_assignment: { revision: 1, application: { id: 'app-1', name: 'Checkout' }, releases: [] },
      script: {
        name: 'Application Script', version: '1.0.0', protocol: 'http', config: { base_url: '' },
        actions: [{ name: 'Call', type: 'http', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
      },
    }
    apiMock.listScripts.mockResolvedValueOnce({ scripts: [assigned], count: 1 })
    apiMock.getApplicationSecretStatuses.mockResolvedValueOnce({
      application_id: 'app-1', project_id: 'project-1',
      secrets: [{ name: 'LOGIN_TOKEN', configured: true, source_scope: 'application' }],
      capabilities: { provider: 'encrypted_database', writable: true },
    })
    await act(async () => root.render(<ScriptsPage />))
    await flushPromises()
    await flushPromises()
    expect(apiMock.getApplicationSecretStatuses).toHaveBeenCalledWith('app-1', ['LOGIN_TOKEN'])
    expect(apiMock.getProjectSecretStatuses).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Application Script')
    expect(container.textContent).not.toContain('Missing secrets')
  })

  it('rechecks secret readiness when a deleted ID reappears in the refreshed catalog', async () => {
    const secretScript = {
      ...scriptRecord('script-cache', 'Cached Secret Script', 'project-1'),
      script: {
        name: 'Cached Secret Script',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: '' },
        actions: [{ name: 'Call', type: 'http', target: '/', headers: { Authorization: 'Bearer {{secret.CACHED_TOKEN}}' } }],
      },
    }
    const refreshed = deferred<{ scripts: typeof secretScript[]; count: number }>()
    apiMock.listScripts.mockResolvedValueOnce({ scripts: [secretScript], count: 1 }).mockReturnValueOnce(refreshed.promise)
    apiMock.getProjectSecretStatuses.mockResolvedValueOnce({
      project_id: 'project-1',
      secrets: [{ name: 'CACHED_TOKEN', configured: true }],
      capabilities: { provider: 'encrypted_database', writable: true },
    })
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValue(true)

    await act(async () => root.render(<ScriptsPage />))
    await flushPromises()
    await flushPromises()
    await act(async () => {
      container.querySelector('.script-row-toggle')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    const rail = container.querySelector('[data-testid="script-library-right-rail"]')!
    const deleteButton = Array.from(rail.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Delete')
    expect(deleteButton).toBeDefined()
    await act(async () => {
      deleteButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    await act(async () => { refreshed.resolve({ scripts: [secretScript], count: 1 }) })
    await flushPromises()
    expect(apiMock.listScripts).toHaveBeenCalledTimes(2)
    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledTimes(2)
    expect(healthLabels(container)).not.toContain('Checking secrets')
    confirmSpy.mockRestore()
  })

  it('retries only the failed script secret check', async () => {
    const scripts = ['ALPHA_TOKEN', 'BETA_TOKEN'].map((secretName, index) => ({
      ...scriptRecord(`script-${index + 1}`, index === 0 ? 'Alpha Script' : 'Beta Script', 'project-1'),
      script: {
        name: index === 0 ? 'Alpha Script' : 'Beta Script',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: '' },
        actions: [{ name: 'Call', type: 'http', target: '/', headers: { Authorization: `Bearer {{secret.${secretName}}}` } }],
      },
    }))
    apiMock.listScripts.mockResolvedValueOnce({ scripts, count: scripts.length })
    apiMock.getProjectSecretStatuses
      .mockRejectedValueOnce(new Error('status unavailable'))
      .mockResolvedValueOnce({
        project_id: 'project-1',
        secrets: [{ name: 'ALPHA_TOKEN', configured: true }],
        capabilities: { provider: 'encrypted_database', writable: true },
      })

    await act(async () => root.render(<ScriptsPage />))
    await flushPromises()
    await flushPromises()

    const alphaRow = Array.from(container.querySelectorAll('tr')).find(row => row.textContent?.includes('Alpha Script'))
    await act(async () => alphaRow?.querySelector('.script-row-toggle')?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()
    const rail = container.querySelector('[data-testid="script-library-right-rail"]')!
    const retry = Array.from(rail.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Retry secret check')
    expect(retry).toBeDefined()
    await act(async () => retry?.dispatchEvent(new MouseEvent('click', { bubbles: true })))
    await flushPromises()
    await flushPromises()

    expect(apiMock.getProjectSecretStatuses).toHaveBeenNthCalledWith(1, 'project-1', ['ALPHA_TOKEN', 'BETA_TOKEN'])
    expect(apiMock.getProjectSecretStatuses).toHaveBeenNthCalledWith(2, 'project-1', ['ALPHA_TOKEN'])
    expect(healthLabels(alphaRow)).not.toContain('Secret status unavailable')
    const betaRow = Array.from(container.querySelectorAll('tr')).find(row => row.textContent?.includes('Beta Script'))
    expect(healthLabels(betaRow)).toContain('Secret status unavailable')
  })

  it('canonicalizes every backend-valid secret reference before readiness lookup', async () => {
    const script = {
      ...scriptRecord('script-1', 'Canonical Secrets', 'project-1'),
      script: {
        name: 'Canonical Secrets',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: '' },
        actions: [{
          name: 'Call', type: 'http', target: '/',
          headers: { Authorization: 'Bearer {{secret.login-token}} {{secret.1token}}' },
        }],
      },
    }
    apiMock.listScripts.mockResolvedValueOnce({ scripts: [script], count: 1 })
    apiMock.getProjectSecretStatuses.mockResolvedValueOnce({
      project_id: 'project-1',
      secrets: [
        { name: 'LOGIN_TOKEN', configured: true },
        { name: '1TOKEN', configured: true },
      ],
      capabilities: { provider: 'encrypted_database', writable: true },
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith('project-1', ['1TOKEN', 'LOGIN_TOKEN'])
    const row = Array.from(container.querySelectorAll('tr')).find(candidate => candidate.textContent?.includes('Canonical Secrets'))
    expect(healthLabels(row)).not.toContain('missing secret')
  })

  it('does not issue ID-routed requests or actions for scripts with missing or noncanonical IDs', async () => {
    apiMock.listScripts.mockResolvedValueOnce({
      scripts: [
        {
          ...scriptRecord('', 'Legacy Blank ID', 'project-1'),
          ref_key: 'LOC-SCR-0015-v1',
        },
        {
          ...scriptRecord(' addressable-script ', 'Legacy Whitespace ID', 'project-1'),
          ref_key: 'LOC-SCR-0016-v1',
        },
        scriptRecord('addressable-script', 'Addressable Script', 'project-1'),
      ],
      count: 3,
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })
    await flushPromises()
    await flushPromises()

    expect(apiMock.getScriptSecretStatus).not.toHaveBeenCalled()
    expect(apiMock.getProjectSecretStatuses).not.toHaveBeenCalled()

    const legacyRow = Array.from(container.querySelectorAll('tbody > tr'))
      .find(row => row.textContent?.includes('Legacy Blank ID'))
    expect(legacyRow).toBeDefined()
    expect(healthLabels(legacyRow)).toContain('Script unavailable')
    expect(legacyRow?.textContent).toContain('Unavailable')
    expect(Array.from(legacyRow?.querySelectorAll('button') || []).some(button => (
      ['Edit', 'Delete', 'GitHub', 'Push', 'Compare'].includes(button.textContent?.trim() || '')
    ))).toBe(false)
    expect(legacyRow?.querySelector<HTMLButtonElement>('.script-row-toggle')?.disabled).toBe(true)

    const whitespaceRow = Array.from(container.querySelectorAll('tbody > tr'))
      .find(row => row.textContent?.includes('Legacy Whitespace ID'))
    expect(healthLabels(whitespaceRow)).toContain('Script unavailable')
    expect(whitespaceRow?.textContent).toContain('Unavailable')
    expect(whitespaceRow?.querySelector<HTMLButtonElement>('.script-row-toggle')?.disabled).toBe(true)
  })

  it('routes sample import edit handoff through the draft editor and into persisted edit mode after save', async () => {
    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()

    expect(apiMock.listScripts).toHaveBeenCalledWith('project-1')

    expect(container.textContent).toContain('Script library')
    expect(container.textContent).toContain('Existing Script')
    expect(healthLabels(container)).toContain('Needs review, score 72')
    expect(healthLabels(container)).toContain('View 1 warning detail')
    const libraryHeaders = Array.from(container.querySelectorAll('th')).map(th => th.textContent || '')
    expect(libraryHeaders.some(header => header.includes('Script'))).toBe(true)
    expect(libraryHeaders.some(header => header.includes('Usage'))).toBe(true)
    expect(container.textContent).toContain('0 scenarios')

    const existingRow = Array.from(container.querySelectorAll('tr')).find(row => row.textContent?.includes('Existing Script'))
    expect(existingRow).toBeTruthy()
    if (!existingRow) {
      return
    }
    const existingRowToggle = existingRow.querySelector<HTMLButtonElement>('.script-row-toggle')
    expect(existingRowToggle).not.toBeNull()

    await act(async () => {
      existingRowToggle?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(container.textContent).toContain('Authoring health inputs')
    expect(container.textContent).toContain('warnings · warning · 1')
    expect(container.textContent).toContain('Validation warnings need review before promotion.')

    await clickButton('Script builder')

    expect(container.textContent).toContain('Create script')
    expect(container.textContent).toContain('Create a script')

    // A sample is an import source, not an editor.
    await clickButton('Import')

    const sampleButton = Array.from(container.querySelectorAll('button')).find(button => (button.getAttribute('aria-label') || button.textContent || '').includes('Request / Response Sample'))
    expect(sampleButton).toBeTruthy()
    if (!sampleButton) {
      return
    }

    await act(async () => {
      sampleButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await act(async () => {
      await vi.dynamicImportSettled()
    })
    await flushPromises()

    expect(container.querySelector('[data-testid="sample-import"]')).not.toBeNull()

    const sampleEditButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-sample-edit'))
    expect(sampleEditButton).toBeTruthy()
    if (!sampleEditButton) {
      return
    }

    await act(async () => {
      sampleEditButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:Sample Draft')

    apiMock.getScript.mockResolvedValueOnce({ script: { name: 'Canonical saved script', protocol: 'http', actions: [] } })
    const saveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-save'))
    expect(saveButton).toBeTruthy()
    if (!saveButton) {
      return
    }

    await act(async () => {
      saveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.listScripts).toHaveBeenCalledTimes(2)
    expect(apiMock.listScripts).toHaveBeenLastCalledWith('project-1')
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(apiMock.getScript).toHaveBeenCalledWith('saved-script-1')
    expect(container.textContent).toContain('editor:Canonical saved script')
    expect(container.textContent).toContain('script-id:saved-script-1')
  })

  it('toggles between the script library and script builder', async () => {
    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()

    let toggleButtons = Array.from(container.querySelectorAll('.script-page-toggle button'))
    expect(toggleButtons.find(button => button.textContent?.includes('Script library'))?.getAttribute('aria-pressed')).toBe('true')
    expect(toggleButtons.find(button => button.textContent?.includes('Script builder'))?.getAttribute('aria-pressed')).toBe('false')
    expect(container.textContent).toContain('Script library')
    expect(container.textContent).not.toContain('Script library (')
    expect(container.textContent).not.toContain('Create a script')
    expect(container.textContent).toContain('Script assets')
    expect(container.textContent).toContain('Run release')
    expect(container.textContent).toContain('Search scripts')
    expect(container.textContent).not.toContain('Asset Type')
    // Only a row's closed "More" menu explains its disabled Push; the page itself does not.
    const visible = container.cloneNode(true) as HTMLElement
    visible.querySelectorAll('[hidden]').forEach(element => element.remove())
    expect(visible.textContent).not.toContain('Select a Remote Workspace first.')

    await clickButton('Script builder')

    toggleButtons = Array.from(container.querySelectorAll('.script-page-toggle button'))
    expect(toggleButtons.find(button => button.textContent?.includes('Script library'))?.getAttribute('aria-pressed')).toBe('false')
    expect(toggleButtons.find(button => button.textContent?.includes('Script builder'))?.getAttribute('aria-pressed')).toBe('true')
    expect(container.textContent).toContain('Create a script')
    expect(container.textContent).not.toContain('Script library (')
    await clickButton('Copy')
    const builderHeaders = Array.from(container.querySelectorAll('.script-create-existing-table th')).map(header => header.textContent || '')
    expect(builderHeaders.some(header => header.includes('Source'))).toBe(false)
    expect(builderHeaders.some(header => header.includes('Script'))).toBe(true)
    expect(builderHeaders.some(header => header.includes('Health'))).toBe(true)
    expect(builderHeaders.some(header => header.includes('Usage'))).toBe(true)
    expect(builderHeaders.some(header => header.includes('Run releases'))).toBe(true)
    expect(builderHeaders.some(header => header.includes('Created'))).toBe(true)
    expect(builderHeaders.some(header => header.includes('Last run'))).toBe(true)
    expect(builderHeaders.some(header => header.includes('Actions'))).toBe(true)

    await clickButton('Script library')

    toggleButtons = Array.from(container.querySelectorAll('.script-page-toggle button'))
    expect(toggleButtons.find(button => button.textContent?.includes('Script library'))?.getAttribute('aria-pressed')).toBe('true')
    expect(toggleButtons.find(button => button.textContent?.includes('Script builder'))?.getAttribute('aria-pressed')).toBe('false')
    expect(container.textContent).toContain('Script library')
    expect(container.textContent).not.toContain('Script library (')
    expect(container.textContent).not.toContain('Create a script')
  })

  it('renders only one script page toggle when the title bar provider is present', async () => {
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptsPage />
        </TopbarContributionProvider>,
      )
    })

    await flushPromises()

    let toggleButtons = Array.from(container.querySelectorAll('.script-page-toggle button'))
    expect(toggleButtons.map(button => button.textContent)).toEqual(['Script library', 'Script builder'])
    expect(toggleButtons.find(button => button.textContent?.includes('Script library'))?.getAttribute('aria-pressed')).toBe('true')

    const builderButton = toggleButtons.find(button => button.textContent?.includes('Script builder'))
    expect(builderButton).toBeDefined()
    await act(async () => {
      builderButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    toggleButtons = Array.from(container.querySelectorAll('.script-page-toggle button'))
    expect(toggleButtons).toHaveLength(2)
    expect(toggleButtons.find(button => button.textContent?.includes('Script library'))?.getAttribute('aria-pressed')).toBe('false')
    expect(toggleButtons.find(button => button.textContent?.includes('Script builder'))?.getAttribute('aria-pressed')).toBe('true')
    expect(container.textContent).toContain('Create a script')
    expect(container.querySelectorAll('[data-testid="topbar-contribution"] .script-page-toggle')).toHaveLength(1)
  })

  it('sends a role that cannot manage scripts from the builder to the library', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValue({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [{
        id: 'scripts_and_imports',
        name: 'Scripts, Imports, and Replay',
        description: '',
        operations: [{ id: 'manage_scripts', label: 'Manage scripts', allowed: false }],
      }],
    })
    await act(async () => {
      root.render(
        <TopbarContributionProvider>
          <TopbarContributionHarness />
          <ScriptsPage key="builder" initialMode="create-options" />
        </TopbarContributionProvider>,
      )
    })
    await flushPromises()
    expect(container.textContent).toContain('can view scripts but not create or edit them')
  })

  it('consolidates source import choices under one create workflow', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    const workflowCards = Array.from(container.querySelectorAll('.script-workflow-card')).map(button => button.textContent || '')
    expect(workflowCards).toHaveLength(4)
    expect(workflowCards.some(label => label.includes('Create'))).toBe(true)
    expect(workflowCards.some(label => label.includes('Use Template'))).toBe(false)
    expect(workflowCards.some(label => label.includes('Build Manually'))).toBe(false)
    expect(workflowCards.some(label => label.includes('Import'))).toBe(true)
    expect(workflowCards.some(label => label.includes('Start From Source'))).toBe(false)
    expect(workflowCards.some(label => label.includes('Import Existing'))).toBe(false)

    await clickButton('Import')
    await flushPromises()

    expect(container.textContent).toContain('Contracts & collections')
    expect(container.textContent).toContain('Traffic & samples')
    expect(container.textContent).toContain('Legacy & tool exports')
    expect(container.textContent).toContain('Messaging & cloud artifacts')
    expect(container.textContent).toContain('Reviews')
    expect(container.textContent).not.toContain('Import OpenAPI')
    expect(container.textContent).not.toContain('Import Postman')
    expect(container.textContent).not.toContain('Import WSDL')
    expect(container.textContent).not.toContain('Import HAR')
    expect(container.textContent).not.toContain('Import DevWeb')
    expect(container.textContent).not.toContain('Salesforce family')
    expect(container.textContent).not.toContain('Salesforce HAR')

    const countImportOption = (label: string) =>
      Array.from(container.querySelectorAll('.script-create-import-table tbody tr .script-import-row-title')).filter(title => title.textContent === label).length

    expect(countImportOption('OpenAPI / Swagger')).toBe(1)
    expect(countImportOption('Postman Collection')).toBe(1)
    expect(countImportOption('WSDL / SOAP')).toBe(1)
    expect(countImportOption('AsyncAPI')).toBe(1)
    expect(countImportOption('RAML / Anypoint')).toBe(1)
    expect(countImportOption('HAR Traffic')).toBe(1)
    expect(countImportOption('Request / Response Sample')).toBe(1)
    expect(countImportOption('Import Java over HTTP')).toBe(0)
    expect(container.textContent).toContain('Java over HTTP')
    expect(countImportOption('Import Loadrunner Script Archive')).toBe(1)
    expect(countImportOption('Import JMeter')).toBe(1)
    expect(countImportOption('DevWeb Source')).toBe(1)
    expect(countImportOption('k6 Script')).toBe(1)
    expect(countImportOption('Event Hubs Capture')).toBe(1)
    expect(countImportOption('Broker Config')).toBe(1)
    expect(countImportOption('Oracle E-Business / Siebel Review')).toBe(1)
    expect(container.querySelectorAll('.script-create-import-table tbody tr')).toHaveLength(16)
    expect(countImportOption('Import SOAP Assets')).toBe(0)
  })

  it('falls back to the built-in source registry when an older controller omits import_surfaces', async () => {
    apiMock.listAuthoringCapabilities.mockResolvedValueOnce({
      sources: [],
      source_map: {},
    })

    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()
    await clickButton('Import')
    await flushPromises()

    expect(container.textContent).toContain('Contracts & collections')
    expect(container.textContent).toContain('Traffic & samples')
    expect(container.textContent).toContain('Messaging & cloud artifacts')
    expect(container.querySelectorAll('.script-create-import-table tbody tr')).toHaveLength(17)
    expect(container.textContent).toContain('HAR Traffic')
    expect(container.textContent).toContain('Oracle E-Business / Siebel Review')
    expect(container.textContent).not.toContain('No import sources are available from this controller.')
  })

  it('opens the recording studio directly from the Record Browser workflow card', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    expect(container.textContent).toContain('Record')
    expect(container.textContent).not.toContain('Browser Recorder')

    await clickButton('Record')
    await act(async () => {
      await vi.dynamicImportSettled()
    })
    await flushPromises()

    expect(container.querySelector('[data-testid="recording-studio"]')).not.toBeNull()
    expect(container.textContent).not.toContain('Browser Recorder')
  })

  it('follows the builder route and reports its tabs and steps for the address', async () => {
    const onAuthoringStateChange = vi.fn()
    const render = async (builderRoute: Parameters<typeof ScriptsPage>[0]['builderRoute']) => {
      await act(async () => {
        root.render(<ScriptsPage initialMode="create" builderRoute={builderRoute} onAuthoringStateChange={onAuthoringStateChange} />)
      })
      await flushPromises()
    }
    const selectedWorkflow = () => container.querySelector('[aria-label="Script creation workflows"] [role="tab"][aria-selected="true"]')?.textContent
    await render({ step: 'create', workflow: 'source' })
    expect(selectedWorkflow()).toContain('Import')
    expect(onAuthoringStateChange).toHaveBeenLastCalledWith(expect.objectContaining({ subView: 'create-options', createWorkflow: 'source', createCategory: 'editors', recordMethod: 'browser' }))

    // Back to an entry naming another tab moves it, in place.
    await render({ step: 'create', workflow: 'start-new', category: 'templates' })
    expect(selectedWorkflow()).toContain('Create')
    expect(container.querySelector('[aria-label="Start new script categories"] [role="tab"][aria-selected="true"]')?.textContent).toContain('Starter templates')

    // The page's own tab change reaches the address.
    await clickButton('Import')
    expect(onAuthoringStateChange).toHaveBeenLastCalledWith(expect.objectContaining({ createWorkflow: 'source' }))

    // A route to Recording Studio opens it, with the method it names.
    await render({ step: 'record', method: 'proxy' })
    await act(async () => {
      await vi.dynamicImportSettled()
    })
    await flushPromises()
    expect(container.querySelector('[data-testid="recording-studio"]')).not.toBeNull()
    expect(onAuthoringStateChange).toHaveBeenLastCalledWith(expect.objectContaining({ subView: 'recorder', recordMethod: 'proxy' }))

    // And to the library.
    await render({ step: 'list' })
    expect(onAuthoringStateChange).toHaveBeenLastCalledWith(expect.objectContaining({ subView: 'list' }))
  })

  it('reopens Recording Studio with the method last used when the route names none', async () => {
    const onAuthoringStateChange = vi.fn()
    const renderRecorder = async () => {
      await act(async () => {
        root.render(<ScriptsPage initialMode="create" builderRoute={{ step: 'record' }} onAuthoringStateChange={onAuthoringStateChange} />)
      })
      await act(async () => {
        await vi.dynamicImportSettled()
      })
      await flushPromises()
    }
    await renderRecorder()
    expect(container.querySelector('[data-testid="recording-studio"]')?.textContent).toContain('recording-studio:browser')
    await clickButton('mock-record-proxy')
    expect(window.localStorage.getItem('apexload.recordingMethod')).toBe('proxy')
    // The studio's own fallback (proxy unavailable) is not a choice to keep.
    await clickButton('mock-fallback-browser')
    expect(container.querySelector('[data-testid="recording-studio"]')?.textContent).toContain('recording-studio:browser')
    expect(window.localStorage.getItem('apexload.recordingMethod')).toBe('proxy')

    await act(async () => root.unmount())
    root = createRoot(container)
    await renderRecorder()
    expect(container.querySelector('[data-testid="recording-studio"]')?.textContent).toContain('recording-studio:proxy')
    expect(onAuthoringStateChange).toHaveBeenLastCalledWith(expect.objectContaining({ subView: 'recorder', recordMethod: 'proxy' }))
  })

  it('remembers device method, routes recordSession, preserves RecordingStudio behind ScriptEditor across saves, and clears session on project change', async () => {
    const onAuthoringStateChange = vi.fn()
    const onScriptSaved = vi.fn()
    await act(async () => {
      root.render(
        <ScriptsPage
          initialMode="create"
          builderRoute={{ step: 'record', method: 'device', session: 'brec-99' }}
          onAuthoringStateChange={onAuthoringStateChange}
          onScriptSaved={onScriptSaved}
        />,
      )
    })
    await act(async () => {
      await vi.dynamicImportSettled()
    })
    await flushPromises()

    expect(container.querySelector('[data-testid="recording-studio"]')?.getAttribute('data-session-id')).toBe('brec-99')
    expect(onAuthoringStateChange).toHaveBeenLastCalledWith(expect.objectContaining({
      subView: 'recorder',
      recordMethod: 'device',
      recordSession: 'brec-99',
    }))

    // Selecting device interactively remembers it in localStorage
    await clickButton('mock-record-device')
    expect(window.localStorage.getItem('apexload.recordingMethod')).toBe('device')

    // Mutate local state inside RecordingStudio, update session, then open ScriptEditor from recording
    await clickButton('mock-session-open')
    expect(onAuthoringStateChange).toHaveBeenLastCalledWith(expect.objectContaining({
      subView: 'recorder',
      recordSession: 'brec-42',
    }))
    const studioInput = () => container.querySelector<HTMLInputElement>('input[aria-label="mock-recording-studio-state"]')!
    setInputValue(studioInput(), 'unsaved-review-preserved')

    await clickButton('mock-recording-edit')
    await flushPromises()
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="recording-studio"]')?.getAttribute('data-hidden')).toBe('true')
    expect(studioInput().value).toBe('unsaved-review-preserved')
    expect(Array.from(container.querySelectorAll('button')).some(b => b.textContent === 'Back to recording review')).toBe(true)

    expect(container.querySelector('[data-testid="script-editor"]')?.getAttribute('data-retained-guards')).toBe(
      'RecordingStudio,BrowserRecorderControlPanel,DeviceCapturePanel,recording-profiles',
    )

    // Saving from the draft editor transitions create -> edit while keeping RecordingStudio retained and keepAuthoringOpen=true
    const saveBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'mock-save')!
    await act(async () => saveBtn.click())
    await flushPromises()
    await act(async () => {
      await new Promise(resolve => setTimeout(resolve, 0))
    })
    expect(onScriptSaved).toHaveBeenCalledWith(expect.objectContaining({ id: 'saved-script-1' }), { keepAuthoringOpen: true })
    expect(container.querySelector('[data-testid="recording-studio"]')?.getAttribute('data-hidden')).toBe('true')
    expect(studioInput().value).toBe('unsaved-review-preserved')

    // Returning via Back to recording review unhides the retained studio with brec-42 restored
    const returnBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('button')).find(b => b.textContent === 'Back to recording review')!
    await act(async () => returnBtn.click())
    await flushPromises()
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.querySelector('[data-testid="recording-studio"]')?.getAttribute('data-hidden')).toBe('false')
    expect(container.querySelector('[data-testid="recording-studio"]')?.getAttribute('data-session-id')).toBe('brec-42')
    expect(studioInput().value).toBe('unsaved-review-preserved')
    expect(onAuthoringStateChange).toHaveBeenLastCalledWith(expect.objectContaining({
      subView: 'recorder',
      recordSession: 'brec-42',
    }))

    // Switching projects closes the active recorder and clears recordSession cleanly
    const previousProject = projectState.activeProject
    try {
      projectState.activeProject = { id: 'project-2', name: 'Catalog', created_at: '', updated_at: '' }
      await act(async () => {
        root.render(
          <ScriptsPage
            initialMode="create"
            builderRoute={{ step: 'record', method: 'device', session: 'brec-42' }}
            onAuthoringStateChange={onAuthoringStateChange}
            onScriptSaved={onScriptSaved}
          />,
        )
      })
      await flushPromises()
      expect(container.querySelector('[data-testid="recording-studio"]')).toBeNull()
      expect(onAuthoringStateChange).toHaveBeenLastCalledWith(expect.objectContaining({
        subView: 'list',
        recordSession: null,
      }))
    } finally {
      projectState.activeProject = previousProject
    }
  })

  it('clears recordSession when navigating from a sessioned record route to a sessionless record route', async () => {
    const onAuthoringStateChange = vi.fn()
    await act(async () => {
      root.render(
        <ScriptsPage
          initialMode="create"
          builderRoute={{ step: 'record', method: 'browser', session: 'brec-99' }}
          onAuthoringStateChange={onAuthoringStateChange}
        />,
      )
    })
    await act(async () => {
      await vi.dynamicImportSettled()
    })
    await flushPromises()
    expect(container.querySelector('[data-testid="recording-studio"]')?.getAttribute('data-session-id')).toBe('brec-99')

    await act(async () => {
      root.render(
        <ScriptsPage
          initialMode="create"
          builderRoute={{ step: 'record', method: 'browser' }}
          onAuthoringStateChange={onAuthoringStateChange}
        />,
      )
    })
    await flushPromises()
    expect(container.querySelector('[data-testid="recording-studio"]')?.getAttribute('data-session-id')).toBe('')
    expect(onAuthoringStateChange).toHaveBeenLastCalledWith(expect.objectContaining({
      subView: 'recorder',
      recordMethod: 'browser',
      recordSession: null,
    }))
  })

  it('says when templates and blocks are loading or failed, and retries, instead of an empty catalog', async () => {
    let failFirst!: (error: Error) => void
    apiMock.listAuthoringTemplates
      .mockReturnValueOnce(new Promise((_, reject) => { failFirst = reject }))
      .mockResolvedValueOnce({ templates: [], count: 0 })
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Create')
    await clickButton('Starter templates')
    const tabCount = (label: string) => Array.from(container.querySelectorAll('.script-create-category-tabs [role="tab"]'))
      .find(tab => tab.textContent?.startsWith(label))?.querySelector('strong')?.textContent ?? null
    // Loading: no count yet, and no claim that the controller has none.
    expect(tabCount('Starter templates')).toBeNull()
    expect(tabCount('Blank & assisted editors')).not.toBeNull()
    expect(container.textContent).toContain('Loading starter templates and reusable blocks…')
    expect(container.textContent).not.toContain('No starter templates are available')

    await act(async () => failFirst(new Error('catalog unavailable')))
    await flushPromises()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Starter templates and reusable blocks could not be loaded. catalog unavailable')
    expect(tabCount('Starter templates')).toBeNull()

    const retry = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Retry')!
    await act(async () => retry.click())
    await flushPromises()
    expect(apiMock.listAuthoringTemplates).toHaveBeenCalledTimes(2)
    expect(tabCount('Starter templates')).toBe('0')
    expect(container.textContent).toContain('No starter templates are available from this controller.')
  })

  it('keeps the current project catalog when a Retry for the previous project answers late', async () => {
    const template = (name: string) => ({ id: name, name, description: '', protocol: 'http', use_case: 'smoke', tags: [], script: { name, version: '1', protocol: 'http', config: {}, actions: [] } })
    let answerRetry!: (value: unknown) => void
    apiMock.listAuthoringTemplates
      .mockRejectedValueOnce(new Error('catalog unavailable'))
      .mockReturnValueOnce(new Promise(resolve => { answerRetry = resolve }))
      .mockResolvedValueOnce({ templates: [template('Template B')], count: 1 })
    const props = {
      onBack: vi.fn(), onStartApiScript: vi.fn(), onStartSoapScript: vi.fn(), onStartJavaHttpScript: vi.fn(),
      onStartWebSocketScript: vi.fn(), onStartGrpcScript: vi.fn(), onStartDatabaseScript: vi.fn(), onStartNetworkScript: vi.fn(),
      onStartWebScript: vi.fn(), onOpenRecorder: vi.fn(), onStartJmsScript: vi.fn(), onStartKafkaScript: vi.fn(),
      onStartTemplateScript: vi.fn(), onComposeComponent: vi.fn(), onOpenImportSurface: vi.fn(),
      workflow: 'start-new' as const, category: 'templates' as const,
    }
    await act(async () => {
      root.render(<ScriptCreateOptions {...props} projectId="project-a" />)
    })
    await flushPromises()
    const retry = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Retry')!
    await act(async () => retry.click())
    // The page moves to another project before project A's retry answers.
    await act(async () => {
      root.render(<ScriptCreateOptions {...props} projectId="project-b" />)
    })
    await flushPromises()
    expect(container.textContent).toContain('Template B')
    await act(async () => answerRetry({ templates: [template('Template A')], count: 1 }))
    await flushPromises()
    expect(container.textContent).toContain('Template B')
    expect(container.textContent).not.toContain('Template A')
  })

  it('lists reviews under their own heading, saying they create no script', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Import')
    const reviewsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('.script-create-category-tabs [role="tab"]')).find(tab => tab.textContent?.includes('Reviews'))
    expect(reviewsTab).toBeTruthy()
    await act(async () => { reviewsTab?.click() })
    expect(container.querySelector('.script-create-import-table')?.textContent).toContain('Oracle E-Business / Siebel Review')
    expect(container.querySelector('.script-create-group-note')?.textContent).toContain('they do not create a script')
  })

  it('consolidates template and manual choices under Create a script', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await clickButton('Create')

    const lanes = Array.from(container.querySelectorAll('.script-create-lane.full'))
    expect(lanes).toHaveLength(1)
    expect(container.textContent).toContain('Starter templates')
    expect(container.textContent).toContain('Blank & assisted editors')
    expect(container.textContent).toContain('Reusable blocks')
    expect(container.querySelectorAll('.script-create-category-tabs [role="tab"]')).toHaveLength(3)
    expect(container.querySelector('.script-create-choice-groups .script-create-option')).toBeNull()

    await clickButton('Blank & assisted editors')

    expect(container.textContent).toContain('API Visual Editor')
    // The sample importer is listed under Import, and the editors most tests
    // start from come first, marked in a neutral style.
    expect(container.textContent).not.toContain('Build From Sample')
    expect(Array.from(container.querySelectorAll('.script-create-table-list tbody tr')).slice(0, 4).map(row => row.querySelector('.script-create-recommended')?.textContent)).toEqual(['Recommended', 'Recommended', 'Recommended', 'Recommended'])
    expect(container.querySelector('.script-create-table-list .script-health-token')).toBeNull()
    expect(container.querySelectorAll('.script-create-table-list')).toHaveLength(1)
    expect(container.textContent).not.toContain('Use Template')
    expect(container.textContent).not.toContain('Build Manually')
  })

  it('models a new draft from an existing saved script without editing the original', async () => {
    apiMock.cloneScriptDraft.mockResolvedValueOnce({
      script: {
        name: 'Existing Script (Copy)',
        version: '1.0.0',
        protocol: 'http',
        project_id: 'project-1',
        config: { base_url: 'https://existing.example.com' },
        actions: [{ name: 'Get Existing', type: 'request', method: 'GET', target: '/existing' }],
        created_at: '2026-05-12T20:00:00Z',
        updated_at: '2026-05-12T20:00:00Z',
      },
    })

    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()
    await clickButton('Copy')

    expect(container.textContent).toContain('Copy a script')
    await clickButton('Existing Script')
    await flushPromises()

    expect(apiMock.cloneScriptDraft).toHaveBeenCalledWith('script-1', {
      import_detected_credential_values: false,
    })
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:Existing Script (Copy)')
    expect(container.textContent).toContain('script-id:none')
  })

  it('ignores a late Model Existing response after authoring navigation', async () => {
    let resolveClone: ((value: {
      script: {
        name: string
        version: string
        protocol: string
        config: { base_url: string }
        actions: unknown[]
      }
      secret_binding_requirements: unknown[]
    }) => void) | undefined
    apiMock.cloneScriptDraft.mockReturnValueOnce(new Promise(resolve => {
      resolveClone = resolve
    }))

    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Copy')

    await clickButton('Existing Script')
    expect(apiMock.cloneScriptDraft).toHaveBeenCalledTimes(1)
    await clickButton('Script library')
    expect(container.textContent).not.toContain('Copy a script')

    await act(async () => {
      resolveClone?.({
        script: {
          name: 'Late Existing Script (Copy)',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://late.example.com' },
          actions: [],
        },
        secret_binding_requirements: [],
      })
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.textContent).not.toContain('Late Existing Script (Copy)')
    expect(container.textContent).toContain('Script library')
  })

  it('optionally migrates recoverable source credentials while always applying safe references', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [{
        id: 'scripts_and_projects',
        name: 'Scripts and projects',
        description: '',
        operations: [
          { id: 'manage_scripts', label: 'Manage scripts', allowed: true },
          { id: 'manage_projects', label: 'Manage projects', allowed: true },
        ],
      }],
    })
    apiMock.getSystemSettings.mockResolvedValueOnce({
      script_imports: { allow_source_secret_migration: true },
    })
    const maskedDraft = {
      name: 'Existing Script (Copy)',
      version: '1.0.0',
      protocol: 'http',
      project_id: 'project-1',
      config: { base_url: 'https://existing.example.com' },
      actions: [{
        name: 'Login',
        type: 'request',
        method: 'POST',
        target: '/login',
        headers: { Authorization: 'Bearer [REDACTED]' },
      }],
    }
    const safeDraft = {
      ...maskedDraft,
      actions: [{
        ...maskedDraft.actions[0],
        headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' },
      }],
    }
    apiMock.cloneScriptDraft.mockResolvedValueOnce({
      script: safeDraft,
      secret_binding_requirements: [{
        id: 'login-token',
        path: '/actions/0/headers/Authorization',
        label: 'Login token',
        suggested_name: 'LOGIN_TOKEN',
        replacement: 'Bearer {{secret.LOGIN_TOKEN}}',
        source_value_available: true,
      }, {
        id: 'redacted-only',
        path: '/actions/0/body/password',
        label: 'Password',
        suggested_name: 'LOGIN_PASSWORD',
        replacement: '{{secret.LOGIN_PASSWORD}}',
      }],
      source_secret_session_id: 'session-1',
      source_value_requirement_ids: ['login-token'],
      secret_provider_capabilities: {
        provider: 'database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: true,
      },
    })
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Copy')

    const migrateToggle = container.querySelector<HTMLInputElement>('.script-create-secret-migration input')
    expect(migrateToggle).not.toBeNull()
    await act(async () => migrateToggle?.click())
    await clickButton('Existing Script')
    await flushPromises()

    expect(apiMock.cloneScriptDraft).toHaveBeenCalledWith('script-1', {
      import_detected_credential_values: true,
    })
    expect(apiMock.applySecretBindings).not.toHaveBeenCalled()
    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith('project-1', ['LOGIN_TOKEN'])
    expect(apiMock.migrateImportSecrets).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'session-1',
      secrets: [{ requirement_id: 'login-token', secret_name: 'LOGIN_TOKEN' }],
    })
    expect(apiMock.discardImportSecretSession).not.toHaveBeenCalled()
    expect(container.textContent).toContain('editor:Existing Script (Copy)')
  })

  it('does not consume a Model Existing source-secret session after navigation during the status probe', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [{
        id: 'scripts_and_projects',
        name: 'Scripts and projects',
        description: '',
        operations: [
          { id: 'manage_scripts', label: 'Manage scripts', allowed: true },
          { id: 'manage_projects', label: 'Manage projects', allowed: true },
        ],
      }],
    })
    apiMock.getSystemSettings.mockResolvedValueOnce({
      script_imports: { allow_source_secret_migration: true },
    })
    apiMock.cloneScriptDraft.mockResolvedValueOnce({
      script: {
        name: 'Existing Script (Copy)',
        version: '1.0.0',
        protocol: 'http',
        project_id: 'project-1',
        config: { base_url: 'https://existing.example.com' },
        actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
      },
      secret_binding_requirements: [{
        id: 'login-token',
        path: '/actions/0/headers/Authorization',
        label: 'Login token',
        suggested_name: 'LOGIN_TOKEN',
        replacement: 'Bearer {{secret.LOGIN_TOKEN}}',
        source_value_available: true,
      }],
      source_secret_session_id: 'session-late',
    })
    let resolveStatus: ((value: unknown) => void) | undefined
    apiMock.getProjectSecretStatuses.mockReturnValueOnce(new Promise(resolve => {
      resolveStatus = resolve
    }))

    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Copy')
    const migrateToggle = container.querySelector<HTMLInputElement>('.script-create-secret-migration input')
    await act(async () => migrateToggle?.click())
    await clickButton('Existing Script')
    await flushPromises()
    expect(apiMock.getProjectSecretStatuses).toHaveBeenCalledWith('project-1', ['LOGIN_TOKEN'])

    await clickButton('Script library')
    await act(async () => {
      resolveStatus?.({ project_id: 'project-1', secrets: [] })
      await Promise.resolve()
      await Promise.resolve()
    })

    expect(apiMock.migrateImportSecrets).not.toHaveBeenCalled()
    expect(apiMock.discardImportSecretSession).toHaveBeenCalledWith({
      project_id: 'project-1',
      source_secret_session_id: 'session-late',
    })
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
  })

  it('opens a safe Model Existing draft when optional source migration conflicts', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({
      enabled: true,
      authenticated: true,
      project_id: 'project-1',
      resources: [{
        id: 'scripts_and_projects',
        name: 'Scripts and projects',
        description: '',
        operations: [
          { id: 'manage_scripts', label: 'Manage scripts', allowed: true },
          { id: 'manage_projects', label: 'Manage projects', allowed: true },
        ],
      }],
    })
    apiMock.getSystemSettings.mockResolvedValueOnce({
      script_imports: { allow_source_secret_migration: true },
    })
    apiMock.cloneScriptDraft.mockResolvedValueOnce({
      script: {
        name: 'Existing Script (Copy)',
        version: '1.0.0',
        protocol: 'http',
        project_id: 'project-1',
        config: { base_url: 'https://existing.example.com' },
        actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
      },
      secret_binding_requirements: [{
        id: 'login-token',
        path: '/actions/0/headers/Authorization',
        label: 'Login token',
        suggested_name: 'LOGIN_TOKEN',
        replacement: 'Bearer {{secret.LOGIN_TOKEN}}',
        source_value_available: true,
      }],
      source_secret_session_id: 'session-conflict',
    })
    apiMock.migrateImportSecrets.mockRejectedValueOnce(new ApiError('provider write failed', 502, {
      partial: true,
      source_secret_session_consumed: true,
      manual_configuration_required: true,
      remaining_names: ['LOGIN_TOKEN'],
      migrated: [{ name: 'ALREADY_CREATED_TOKEN', provider: 'database' }],
    }))

    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Copy')

    const migrateToggle = container.querySelector<HTMLInputElement>('.script-create-secret-migration input')
    await act(async () => migrateToggle?.click())
    await clickButton('Existing Script')
    await flushPromises()

    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:Existing Script (Copy)')
    expect(container.textContent).toContain('initially-dirty:yes')
    expect(container.textContent).toContain('safe draft was opened without importing detected credential values')
    expect(container.textContent).toContain('Remaining credentials: LOGIN_TOKEN')
    expect(container.textContent).not.toContain('ALREADY_CREATED_TOKEN')
  })

  it('surfaces a recoverable error when an existing script cannot be cloned', async () => {
    apiMock.cloneScriptDraft.mockRejectedValueOnce(new Error('clone source unavailable'))

    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()
    await clickButton('Copy')

    expect(container.textContent).toContain('Copy a script')
    await clickButton('Existing Script')
    await flushPromises()

    expect(apiMock.cloneScriptDraft).toHaveBeenCalledWith('script-1', {
      import_detected_credential_values: false,
    })
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.textContent).toContain('clone source unavailable')
  })

  it('surfaces script library load failures', async () => {
    apiMock.listScripts.mockRejectedValueOnce(new Error('script list unavailable'))

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()

    expect(container.querySelector('[role="alert"]')?.textContent).toContain('script list unavailable')
    expect(container.textContent).toContain('Scripts unavailable. Use Refresh to retry.')
  })

  it('routes an empty library CTA into the start-new workflow', async () => {
    apiMock.listScripts.mockResolvedValueOnce({ scripts: [], count: 0 })

    await act(async () => {
      root.render(<ScriptsPage />)
    })
    await flushPromises()

    const createButton = Array.from(container.querySelectorAll('button'))
      .find(button => button.textContent?.trim() === 'Create your first script')
    expect(createButton).toBeDefined()
    await act(async () => { createButton?.click() })
    await flushPromises()

    expect(container.textContent).toContain('New draft authoring')
    expect(container.textContent).not.toContain('Copy a script')
  })

  it('surfaces authoring-session load failures', async () => {
    apiMock.listAuthoringSessions.mockRejectedValueOnce(new Error('session list unavailable'))

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()

    expect(container.querySelector('[role="alert"]')?.textContent).toContain('session list unavailable')
    expect(container.textContent).toContain('Existing Script')
  })

  it('recovers the script load notice without clearing an unrelated session failure', async () => {
    apiMock.listScripts.mockRejectedValueOnce(new Error('script list unavailable'))
    apiMock.listAuthoringSessions.mockRejectedValueOnce(new Error('session list unavailable'))

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()

    expect(container.textContent).toContain('script list unavailable')
    expect(container.textContent).toContain('session list unavailable')
    await act(async () => { Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Retry loading scripts')?.click() })
    await flushPromises()
    expect(container.textContent).not.toContain('script list unavailable')
    expect(container.textContent).toContain('session list unavailable')
  })

  it('surfaces script deletion failures without removing the row', async () => {
    apiMock.deleteScript.mockRejectedValueOnce(new Error('delete denied'))
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValueOnce(true)

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()
    await act(async () => {
      container.querySelector('.script-row-toggle')?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    const rail = container.querySelector('[data-testid="script-library-right-rail"]')!
    const deleteButton = Array.from(rail.querySelectorAll<HTMLButtonElement>('button'))
      .find(button => button.textContent === 'Delete')
    expect(deleteButton).toBeDefined()
    await act(async () => {
      deleteButton?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(confirmSpy).toHaveBeenCalled()
    expect(apiMock.deleteScript).toHaveBeenCalledWith('script-1')
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('delete denied')
    expect(container.textContent).toContain('Existing Script')
  })

  it('selects all visible scripts and preserves failed rows after a partial bulk delete', async () => {
    vi.stubGlobal('confirm', vi.fn(() => true))
    let scripts = [
      scriptRecord('script-1', 'Existing Script', 'project-1'),
      scriptRecord('script-2', 'Locked Script', 'project-1'),
    ]
    apiMock.listScripts.mockImplementation(async () => ({ scripts, count: scripts.length }))
    apiMock.deleteScript.mockImplementation(async (id: string) => {
      if (id === 'script-2') throw new Error('script is locked')
      scripts = scripts.filter(script => script.id !== id)
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })
    await flushPromises()

    const selectAll = container.querySelector<HTMLInputElement>('input[aria-label="Select all scripts on this page"]')
    expect(selectAll).not.toBeNull()
    await act(async () => {
      selectAll?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    expect(container.textContent).toContain('Delete Selected (2)')

    await clickButton('Delete Selected (2)')
    await flushPromises()

    expect(apiMock.deleteScript).toHaveBeenCalledTimes(2)
    expect(container.textContent).not.toContain('Existing Script')
    expect(container.textContent).toContain('Locked Script')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Select Locked Script"]')?.checked).toBe(true)
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Deleted 1 of 2 selected scripts')
  })

  it('moves selected scripts, preserves failures for retry, and refreshes folder filtering', async () => {
    let scripts = [
      { ...scriptRecord('script-1', 'First Script', 'project-1'), folder_id: 'a' },
      { ...scriptRecord('script-2', 'Second Script', 'project-1'), folder_id: 'a' },
    ]
    apiMock.listFolders.mockResolvedValue({ folders: [
      { id: 'a', name: 'Source', category: 'scripts', project_id: 'project-1' },
      { id: 'b', name: 'Destination', category: 'scripts', project_id: 'project-1' },
    ], count: 2 } as never)
    apiMock.listScripts.mockImplementation(async () => ({ scripts, count: scripts.length }))
    apiMock.moveScript.mockImplementation(async (id: string, folderId: string) => {
      if (id === 'script-2') throw new Error('Move conflict')
      scripts = scripts.map(script => script.id === id ? { ...script, folder_id: folderId } : script)
      return { id, folder_id: folderId }
    })
    await act(async () => root.render(<ScriptsPage />))
    await flushPromises()
    await act(async () => setSelectValue(container.querySelector('.library-folder-filter') as HTMLSelectElement, 'a'))
    await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Select all scripts on this page"]')?.click())
    await clickButton('Move Selected…')
    const dialog = document.querySelector('[role="dialog"]')!
    await act(async () => setSelectValue(dialog.querySelector('select')!, 'b'))
    await act(async () => [...dialog.querySelectorAll('button')].find(button => button.textContent === 'Move')?.click())
    await flushPromises()
    expect(apiMock.moveScript.mock.calls).toEqual([['script-1', 'b'], ['script-2', 'b']])
    expect(container.querySelector('.scripts-library-table')?.textContent).not.toContain('First Script')
    expect(container.querySelector<HTMLInputElement>('input[aria-label="Select Second Script"]')?.checked).toBe(true)
    expect(document.body.textContent).toContain('Second Script: Move conflict')
    expect(container.querySelector<HTMLSelectElement>('.library-folder-filter')?.value).toBe('a')
    apiMock.moveScript.mockImplementation(async (id: string, folderId: string) => {
      scripts = scripts.map(script => script.id === id ? { ...script, folder_id: folderId } : script)
      return { id, folder_id: folderId }
    })
    await act(async () => [...dialog.querySelectorAll('button')].find(button => button.textContent === 'Retry failed moves')?.click())
    await flushPromises()
    expect(apiMock.moveScript.mock.calls).toEqual([['script-1', 'b'], ['script-2', 'b'], ['script-2', 'b']])
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(container.querySelector('.scripts-library-table')?.textContent).not.toContain('Second Script')
  })

  it('filters the script library by visible script metadata', async () => {
    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()

    await clickButton('Script library')

    const searchInput = container.querySelector('input[type="search"]') as HTMLInputElement | null
    expect(searchInput).toBeTruthy()
    if (!searchInput) {
      return
    }

    await act(async () => {
      setInputValue(searchInput, 'needs_review')
    })

    expect(container.textContent).toContain('Existing Script')
    expect(container.textContent).toContain('1 matching script')

    await act(async () => {
      setInputValue(searchInput, 'does-not-exist')
    })

    expect(container.textContent).toContain('0 matching scripts')
    expect(container.textContent).toContain('No scripts match these filters.')
    expect(container.textContent).not.toContain('Existing Script')
    await clickButton('Reset filters')
    expect(searchInput.value).toBe('')
    expect(container.textContent).toContain('Existing Script')
    expect(container.querySelector('.script-health-filter[aria-pressed="true"]')?.textContent).toContain('All')
  })

  it('filters the script library by associated release and shows release and create date columns', async () => {
    apiMock.listFolders.mockResolvedValueOnce({
      folders: [
        { id: 'folder-checkout', project_id: 'project-1', name: 'Checkout APIs', category: 'scripts', created_at: '', updated_at: '' },
        { id: 'folder-payments', project_id: 'project-1', name: 'Payments APIs', category: 'scripts', created_at: '', updated_at: '' },
      ],
      count: 2,
    } as never)
    apiMock.listScripts.mockResolvedValueOnce({
      scripts: [
        {
          id: 'script-checkout',
          name: 'Checkout Script',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-12T20:00:00Z',
          scenario_count: 1,
          folder_id: 'folder-checkout',
          associated_releases: [{ id: 'release-29', name: 'PI29', application_id: 'app-1' }],
          scenario_run_releases: [],
          last_run_at: '',
        },
        {
          id: 'script-payments',
          name: 'Payments Script',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-13T20:00:00Z',
          scenario_count: 1,
          folder_id: 'folder-payments',
          associated_releases: [{ id: 'release-30', name: 'PI30', application_id: 'app-1' }],
          scenario_run_releases: [],
          last_run_at: '',
        },
      ],
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()

    const headers = Array.from(container.querySelectorAll('th')).map(th => th.textContent || '')
    expect(headers.some(header => header.includes('Script'))).toBe(true)
    expect(headers.some(header => header.includes('Protocol'))).toBe(true)
    expect(headers.some(header => header.includes('Folder'))).toBe(true)
    expect(headers.some(header => header.includes('Assignment'))).toBe(true)
    expect(container.textContent).toContain('Checkout Script')
    expect(container.textContent).toContain('Payments Script')

    const releaseFilter = container.querySelector('select.library-release-filter') as HTMLSelectElement | null
    expect(releaseFilter).toBeTruthy()
    if (!releaseFilter) return

    expect(Array.from(releaseFilter.options).map(option => option.textContent)).toEqual(['All releases', 'PI29', 'PI30'])

    await act(async () => {
      setSelectValue(releaseFilter, 'PI29')
    })

    expect(container.textContent).toContain('1 matching script')
    expect(container.textContent).toContain('Checkout Script')
    expect(container.textContent).not.toContain('Payments Script')

    await act(async () => {
      setSelectValue(releaseFilter, 'PI30')
    })

    expect(container.textContent).toContain('Payments Script')
    expect(container.textContent).not.toContain('Checkout Script')

    await act(async () => {
      setSelectValue(container.querySelector('select.library-release-filter') as HTMLSelectElement, 'all')
      setSelectValue(container.querySelector('select.library-folder-filter') as HTMLSelectElement, 'folder-checkout')
    })
    expect(container.textContent).toContain('Checkout Script')
    expect(container.textContent).not.toContain('Payments Script')

    await act(async () => {
      setSelectValue(container.querySelector('select.library-folder-filter') as HTMLSelectElement, 'all')
    })
    const folderSort = Array.from(container.querySelectorAll<HTMLButtonElement>('th button'))
      .find(button => button.textContent?.includes('Folder'))
    await act(async () => folderSort?.click())
    const firstScriptRow = container.querySelector<HTMLTableRowElement>('.scripts-library-table tbody tr')
    expect(firstScriptRow?.textContent).toContain('Checkout Script')
  })

  it('does not warn about optional remotes in a local script library', async () => {
    const onNavigate = vi.fn()

    await act(async () => {
      root.render(<ScriptsPage onNavigate={onNavigate} />)
    })

    await flushPromises()

    const noRemoteButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('No Remote Workspace'))
    const credentialsButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Credentials Missing'))
    expect(noRemoteButton).toBeUndefined()
    expect(credentialsButton).toBeUndefined()
    expect(onNavigate).not.toHaveBeenCalled()
  })

  it('notifies the parent topbar when a library script opens in edit mode', async () => {
    const onAuthoringStateChange = vi.fn()
    apiMock.getScript.mockResolvedValueOnce({
      script: {
        id: 'script-1',
        name: 'Existing Script',
        version: '1.0.0',
        protocol: 'http',
        config: { base_url: 'https://scripts.example.com' },
        actions: [],
      },
    })

    await act(async () => {
      root.render(<ScriptsPage onAuthoringStateChange={onAuthoringStateChange} />)
    })

    await flushPromises()

    const editButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.trim() === 'Edit')
    expect(editButton).toBeTruthy()
    if (!editButton) return

    await act(async () => {
      editButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.getScript).toHaveBeenCalledWith('script-1')
    // The authoring surface is loaded lazily; wait for it rather than for a
    // fixed number of ticks, which only held when an earlier test had loaded it.
    await vi.waitFor(() => expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull(), { timeout: 5000 })
    expect(onAuthoringStateChange).toHaveBeenCalledWith(expect.objectContaining({ subView: 'edit', editingId: 'script-1', importLauncher: null, importMode: null }))
  })

  it('filters the script library by authoring health categories', async () => {
    apiMock.listScripts.mockResolvedValueOnce({
      scripts: [
        {
          id: 'blocked-script',
          name: 'Blocked Script',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-12T20:00:00Z',
          authoring_health: { score: 20, status: 'blocked', inputs: [{ key: 'validation', status: 'blocker', summary: 'Script has blocking validation errors.' }] },
        },
        {
          id: 'runtime-script',
          name: 'Runtime Warning Script',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-12T20:00:00Z',
          authoring_health: { score: 70, status: 'needs_review', inputs: [{ key: 'runtime_parity', status: 'warning', summary: 'Runtime parity warning requires review.' }] },
        },
        {
          id: 'ai-script',
          name: 'AI Guardrail Script',
          protocol: 'http',
          version: '1.0.0',
          created_at: '2026-05-12T20:00:00Z',
          authoring_health: { score: 80, status: 'needs_review', inputs: [{ key: 'ai_guardrails', status: 'warning', summary: 'AI provenance requires approval.' }] },
        },
      ],
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()

    await clickButton('Script library')

    expect(container.textContent).toContain('Blocked')
    expect(container.textContent).toContain('Runtime Warning')
    expect(container.textContent).toContain('AI Guardrail')

    await clickButton('Runtime Warning')

    expect(container.textContent).toContain('Runtime Warning Script')
    expect(container.textContent).not.toContain('Blocked Script')
    expect(container.textContent).not.toContain('AI Guardrail Script')

    await clickButton('AI Guardrail')

    expect(container.textContent).toContain('AI Guardrail Script')
    expect(container.textContent).not.toContain('Runtime Warning Script')
  })

  it('routes source-guided OpenAPI import through the draft editor', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await clickButton('Import')
    await clickButton('OpenAPI / Swagger')

    expect(container.querySelector('[data-testid="protocol-import-openapi"]')).not.toBeNull()

    await clickButton('mock-openapi-edit')

    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:OPENAPI Draft')
  })

  it('keeps the protocol import review behind the editor after its draft is saved', async () => {
    apiMock.getScriptAuthoring.mockResolvedValueOnce(authoringFixture({ name: 'OPENAPI Draft' }, 'saved-script-1'))
    const onScriptSaved = vi.fn()
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" onScriptSaved={onScriptSaved} />)
    })
    await flushPromises()
    await clickButton('Import')
    await clickButton('OpenAPI / Swagger')
    await vi.waitFor(() => expect(container.querySelector('[data-testid="protocol-import-openapi"]')).not.toBeNull(), { timeout: 5000 })
    await clickButton('mock-openapi-edit')
    await vi.waitFor(() => expect(container.textContent).toContain('Back to import review'), { timeout: 5000 })

    expect(container.textContent).toContain('protocol-review-saved:none')
    await clickButton('mock-save')
    await vi.waitFor(() => expect(container.textContent).toContain('script-id:saved-script-1'), { timeout: 5000 })
    // The retained review is told its draft was saved, so Back does not
    // offer Save (a second copy) for it again.
    expect(container.textContent).toContain('protocol-review-saved:saved-script-1')
    // The saved script's editor still returns to the mounted review, and its
    // guard is still retained rather than silently unregistered.
    expect(container.textContent).toContain('Back to import review')
    expect(container.querySelector('[data-testid="protocol-import-openapi"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="script-editor"]')?.getAttribute('data-retained-guards')).toBe('ProtocolAssetImport')
    expect(onScriptSaved).toHaveBeenCalledWith(expect.objectContaining({ id: 'saved-script-1' }), { keepAuthoringOpen: true })

    // A Back in the save's own turn is the save's return and is ignored
    // (reopenSavedScript); the user's later click is a separate task.
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    await clickButton('Back to import review')
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.querySelector('[data-testid="protocol-import-openapi"]')).not.toBeNull()
  })

  it.each([
    { names: ['diagram.png'], notice: 'diagram.png is not a supported script import format.' },
    { names: ['capture.har', 'notes.txt'], notice: 'Drop HAR captures on their own: notes.txt is not a HAR file.' },
    { names: ['a.har', 'b.har', 'c.json'], notice: 'Drop HAR captures on their own: c.json is not a HAR file.' },
    { names: ['a.har', 'b.har', 'c.har'], notice: 'Drop at most two HAR captures (primary and comparison) at once.' },
  ])('refuses a library drop of $names with a notice', async ({ names, notice }) => {
    await act(async () => root.render(<ScriptsPage />))
    await flushPromises()
    const page = Array.from(container.querySelectorAll<HTMLElement>('.page')).find(element => element.querySelector('.settings-notice, table, h2, button'))!
    const drop = new Event('drop', { bubbles: true, cancelable: true })
    Object.defineProperty(drop, 'dataTransfer', { value: { files: names.map(name => new File(['{}'], name)), types: ['Files'] } })
    await act(async () => { page.dispatchEvent(drop) })
    await flushPromises()
    await vi.waitFor(() => expect(container.querySelector('[role="alert"]')?.textContent).toContain(notice), { timeout: 5000 })
    expect(container.querySelector('[data-testid^="protocol-import-"]')).toBeNull()
  })

  it('opens the HAR importer for a library drop of a capture with its zipped comparison', async () => {
    await act(async () => root.render(<ScriptsPage />))
    await flushPromises()
    const page = Array.from(container.querySelectorAll<HTMLElement>('.page')).find(element => element.querySelector('.settings-notice, table, h2, button'))!
    const drop = new Event('drop', { bubbles: true, cancelable: true })
    Object.defineProperty(drop, 'dataTransfer', { value: { files: [new File(['{}'], 'a.har'), new File(['{}'], 'b.har.zip')], types: ['Files'] } })
    await act(async () => { page.dispatchEvent(drop) })
    await flushPromises()
    await vi.waitFor(() => expect(container.querySelector('[data-testid="protocol-import-har"]')).not.toBeNull(), { timeout: 5000 })
    expect(container.querySelector('[role="alert"]')?.textContent || '').not.toContain('not a HAR file')
  })

  it('refuses a native open of more than two HAR captures with a notice', async () => {
    const handled = vi.fn()
    const files = ['a.har', 'b.har', 'c.har'].map(name => new File(['{}'], name))
    await act(async () => root.render(<ScriptsPage nativeImportRequest={{ id: 1, launcher: 'traffic_har', mode: 'auto_detect', files }} onNativeImportRequestHandled={handled} />))
    await flushPromises()
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('Open at most two HAR captures (primary and comparison) at once; 3 were opened.')
    expect(container.querySelector('[data-testid^="protocol-import-"]')).toBeNull()
    expect(handled).toHaveBeenCalledTimes(1)
  })

  it('routes jmeter import edit handoff through the draft editor', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await clickButton('Import')

    const jmeterButton = Array.from(container.querySelectorAll('button')).find(button => (button.getAttribute('aria-label') || button.textContent || '').includes('Import JMeter'))
    expect(jmeterButton).toBeTruthy()
    if (!jmeterButton) {
      return
    }

    await act(async () => {
      jmeterButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="jmeter-import"]')).not.toBeNull()

    const jmeterEditButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-jmeter-edit'))
    expect(jmeterEditButton).toBeTruthy()
    if (!jmeterEditButton) {
      return
    }

    await act(async () => {
      jmeterEditButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:JMeter Draft')
  })

  it('shows a follow-on notice when a multi-script import also saves a scenario draft', async () => {
    apiMock.getScriptAuthoring.mockResolvedValueOnce(authoringFixture({ name: 'Auth Users' }, 'jmeter-script-1'))
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await clickButton('Import')

    const jmeterButton = Array.from(container.querySelectorAll('button')).find(button => (button.getAttribute('aria-label') || button.textContent || '').includes('Import JMeter'))
    expect(jmeterButton).toBeTruthy()
    if (!jmeterButton) {
      return
    }

    await act(async () => {
      jmeterButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const importSaveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-jmeter-save'))
    expect(importSaveButton).toBeTruthy()
    if (!importSaveButton) {
      return
    }

    await act(async () => {
      importSaveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.listScripts).toHaveBeenCalledTimes(2)
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:Auth Users')
    expect(container.textContent).toContain('script-id:jmeter-script-1')
    expect(container.textContent).toContain('Saved 2 scripts and scenario draft "Imported JMeter Scenario". Reviewing the first saved script.')
  })

  it('keeps the persisted editor open after an import save handoff', async () => {
    apiMock.getScriptAuthoring.mockResolvedValueOnce(authoringFixture({ name: 'Imported Enterprise Script Archive' }, 'imported-script-1'))
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await clickButton('Import')

    const enterpriseArchiveButton = Array.from(container.querySelectorAll('button')).find(button => (button.getAttribute('aria-label') || button.textContent || '').includes('Import Loadrunner Script Archive'))
    expect(enterpriseArchiveButton).toBeTruthy()
    if (!enterpriseArchiveButton) {
      return
    }

    await act(async () => {
      enterpriseArchiveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()

    const importSaveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-enterprise-archive-save'))
    expect(importSaveButton).toBeTruthy()
    if (!importSaveButton) {
      return
    }

    await act(async () => {
      importSaveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.listScripts).toHaveBeenCalledTimes(2)
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:Imported Enterprise Script Archive')
    expect(container.textContent).toContain('script-id:imported-script-1')
  })

  it('exits an active importer when domain feature policy cannot be verified', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Import')
    await flushPromises()

    apiMock.listAuthoringCapabilities.mockRejectedValue(new Error('policy unavailable'))
    await clickButton('Import Loadrunner Script Archive')
    await flushPromises()

    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).toBeNull()
    expect(container.textContent).toContain('Unable to verify domain feature access')
  })

  it('keeps policy retry visible when initial authoring capabilities fail', async () => {
    apiMock.listAuthoringCapabilities.mockRejectedValue(new Error('policy unavailable'))
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()

    expect(container.textContent).toContain('policy unavailable')
    expect(Array.from(container.querySelectorAll('button')).some(button => button.textContent === 'Retry')).toBe(true)
    expect(container.querySelectorAll('.script-workflow-card')).toHaveLength(0)
  })

  it('keeps an open importer mounted when the api object changes', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Import')
    await clickButton('Import Loadrunner Script Archive')
    await flushPromises()
    container.querySelector<HTMLInputElement>('input[aria-label="mock-enterprise-archive-state"]')!.value = 'work-in-progress'
    const accessLoads = apiMock.getAuthEffectiveAccess.mock.calls.length

    // Access reloads for the new api object without denying manage_scripts
    // in between, which would unmount the importer and lose its work.
    currentApi = { ...apiMock }
    try {
      await act(async () => {
        root.render(<ScriptsPage initialMode="create-options" />)
      })
      await flushPromises()
      expect(apiMock.getAuthEffectiveAccess.mock.calls.length).toBeGreaterThan(accessLoads)
      expect(container.querySelector<HTMLInputElement>('input[aria-label="mock-enterprise-archive-state"]')?.value)
        .toBe('work-in-progress')
    } finally {
      currentApi = apiMock
    }
  })

  it('drops manage access when a reload is refused for the session or role', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Import')
    await clickButton('Import Loadrunner Script Archive')
    await flushPromises()
    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()

    apiMock.getAuthEffectiveAccess.mockRejectedValueOnce(Object.assign(new Error('forbidden'), { status: 403 }))
    currentApi = { ...apiMock }
    try {
      await act(async () => {
        root.render(<ScriptsPage initialMode="create-options" />)
      })
      await flushPromises()
      expect(container.querySelector('[data-testid="enterprise-archive-import"]')).toBeNull()
      expect(container.textContent).toContain('can view scripts but not create or edit them')
    } finally {
      currentApi = apiMock
    }
  })

  it('refreshes the library without leaving an enterprise archive that still has unsaved lanes', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()

    await clickButton('Import')
    await clickButton('Import Loadrunner Script Archive')
    const preservedInput = container.querySelector<HTMLInputElement>('input[aria-label="mock-enterprise-archive-state"]')!
    preservedInput.value = 'pending-lane-still-mounted'

    await clickButton('mock-enterprise-archive-refresh-only-save')
    await flushPromises()

    expect(apiMock.listScripts).toHaveBeenCalledTimes(2)
    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.querySelector<HTMLInputElement>('input[aria-label="mock-enterprise-archive-state"]')?.value)
      .toBe('pending-lane-still-mounted')
  })

  it('does not let a late non-navigating save replace the authoring surface opened after Back', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()

    await clickButton('Import')
    await clickButton('Import Loadrunner Script Archive')
    await clickButton('mock-enterprise-archive-close')
    await clickButton('Import')
    await clickButton('Import JMeter')
    expect(container.querySelector('[data-testid="jmeter-import"]')).not.toBeNull()

    await act(async () => {
      publishLateEnterpriseSave?.()
    })
    await flushPromises()

    expect(apiMock.listScripts).toHaveBeenCalledTimes(2)
    expect(container.querySelector('[data-testid="jmeter-import"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.textContent).not.toContain('editor:Late Enterprise Save')
  })

  it('returns Enterprise Script Archive import close actions to the create options shell', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await clickButton('Import')

    const enterpriseArchiveButton = Array.from(container.querySelectorAll('button')).find(button => (button.getAttribute('aria-label') || button.textContent || '').includes('Import Loadrunner Script Archive'))
    expect(enterpriseArchiveButton).toBeTruthy()
    if (!enterpriseArchiveButton) {
      return
    }

    await act(async () => {
      enterpriseArchiveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()
    expect(container.textContent).not.toContain('Back to Create Script')

    const closeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-enterprise-archive-close'))
    expect(closeButton).toBeTruthy()
    if (!closeButton) {
      return
    }

    await act(async () => {
      closeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).toBeNull()
    expect(container.textContent).toContain('Create script')
    await clickButton('Import')
    expect(container.textContent).toContain('Import JMeter')
  })

  it('returns from Enterprise Script Archive review editor options to the converted script review', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await clickButton('Import')

    const enterpriseArchiveButton = Array.from(container.querySelectorAll('button')).find(button => (button.getAttribute('aria-label') || button.textContent || '').includes('Import Loadrunner Script Archive'))
    expect(enterpriseArchiveButton).toBeTruthy()
    if (!enterpriseArchiveButton) {
      return
    }

    await act(async () => {
      enterpriseArchiveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()
    const preservedInput = container.querySelector('input[aria-label="mock-enterprise-archive-state"]') as HTMLInputElement | null
    expect(preservedInput).toBeTruthy()
    if (!preservedInput) {
      return
    }
    preservedInput.value = 'review-state-preserved'

    await clickButton('mock-enterprise-archive-review-option')

    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:Converted Enterprise Script Archive Draft')
    expect(container.textContent).toContain('Back to converted script')
    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()
    // The review stays open behind the editor, so leaving keeps its guard.
    expect(container.querySelector('[data-testid="script-editor"]')?.getAttribute('data-retained-guards')).toBe('enterprise-archive-import')

    await clickButton('Back to converted script')

    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()
    expect((container.querySelector('input[aria-label="mock-enterprise-archive-state"]') as HTMLInputElement | null)?.value).toBe('review-state-preserved')
    expect(container.textContent).toContain('mock-enterprise-archive-review-option')
  })

  it('opens a script saved on the way back even when its save returned no authoring projection', async () => {
    apiMock.getScript.mockResolvedValue({ script: { id: 'saved-script-1', name: 'Converted Enterprise Script Archive Draft', protocol: 'http', version: '1', created_at: '2026-10-09T00:00:00Z' } })
    let loadSaved!: () => void
    apiMock.getScriptAuthoring.mockReturnValue(new Promise(resolve => {
      loadSaved = () => resolve(authoringFixture({ name: 'Converted Enterprise Script Archive Draft' }, 'saved-script-1'))
    }))
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Import')
    await clickButton('Import Loadrunner Script Archive')
    await vi.waitFor(() => expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull(), { timeout: 5000 })
    await clickButton('mock-enterprise-archive-review-option')

    // The saved script carries no projection, so the page loads it; the
    // return that follows the save must not drop that load. Until it lands,
    // the editor and the review behind it stay as they were.
    await clickButton('mock-return-after-saving')
    await flushPromises()
    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="script-editor"]')?.getAttribute('data-retained-guards')).toBe('enterprise-archive-import')
    await act(async () => { loadSaved() })
    await vi.waitFor(() => expect(container.textContent).toContain('script-id:saved-script-1'), { timeout: 5000 })
    expect(apiMock.getScriptAuthoring.mock.calls.some(call => call[0] === 'saved-script-1')).toBe(true)
  })

  it('returns to the review when Back is clicked while a saved script is still loading', async () => {
    apiMock.getScript.mockResolvedValue({ script: { id: 'saved-script-1', name: 'Converted Enterprise Script Archive Draft', protocol: 'http', version: '1', created_at: '2026-10-09T00:00:00Z' } })
    let loadSaved!: () => void
    apiMock.getScriptAuthoring.mockReturnValue(new Promise(resolve => {
      loadSaved = () => resolve(authoringFixture({ name: 'Converted Enterprise Script Archive Draft' }, 'saved-script-1'))
    }))
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Import')
    await clickButton('Import Loadrunner Script Archive')
    await vi.waitFor(() => expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull(), { timeout: 5000 })
    await clickButton('mock-enterprise-archive-review-option')

    // A plain save, then, a moment later, Back.
    const plainSave = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'mock-save')
    expect(plainSave).toBeTruthy()
    await act(async () => { plainSave!.click() })
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
    await clickButton('Back to converted script')
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()
    // The dropped load does not reopen the saved script when it lands.
    await act(async () => { loadSaved() })
    await flushPromises()
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
  })

  describe('a converted draft saved from the editor', () => {
    const onScriptSaved = vi.fn()
    const openTrackedDraft = async () => {
      archiveDraftSaves = []
      onScriptSaved.mockClear()
      apiMock.getScriptAuthoring.mockClear()
      await act(async () => {
        root.render(<ScriptsPage initialMode="create-options" onScriptSaved={onScriptSaved} />)
      })
      await flushPromises()
      await clickButton('Import')
      await clickButton('Import Loadrunner Script Archive')
      await vi.waitFor(() => expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull(), { timeout: 5000 })
      const preservedInput = container.querySelector('input[aria-label="mock-enterprise-archive-state"]') as HTMLInputElement
      preservedInput.value = 'review-state-preserved'
      await clickButton('mock-enterprise-archive-open-tracked')
      expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    }
    const clickExactly = async (label: string) => {
      const button = Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === label)
      expect(button).toBeTruthy()
      await act(async () => { button!.click() })
      await flushPromises()
    }
    const expectBackOnTheReview = () => {
      expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
      expect((container.querySelector('input[aria-label="mock-enterprise-archive-state"]') as HTMLInputElement | null)?.value).toBe('review-state-preserved')
      expect(archiveDraftSaves).toEqual(['saved-script-1'])
      expect(apiMock.getScriptAuthoring.mock.calls.some(call => call[0] === 'saved-script-1')).toBe(false)
      // A page embedding this one still hears of the save, once.
      expect(onScriptSaved).toHaveBeenCalledTimes(1)
      expect(onScriptSaved).toHaveBeenCalledWith(expect.objectContaining({ id: 'saved-script-1' }), { keepAuthoringOpen: true })
    }

    it('goes back to the archive review, which records it as saved', async () => {
      await openTrackedDraft()
      await clickExactly('mock-save')
      expectBackOnTheReview()
    })

    it('goes back to the review once when it was saved on the way back', async () => {
      await openTrackedDraft()
      await clickExactly('mock-return-after-saving')
      expectBackOnTheReview()
    })

    it('opens the saved script when the editor goes on, and the review records it as saved', async () => {
      await openTrackedDraft()
      await clickExactly('mock-save-keep-open')
      expect(archiveDraftSaves).toEqual(['saved-script-1'])
      expect(container.textContent).toContain('script-id:saved-script-1')
      // A Back in the save's own turn belongs to the save; this one is the user's.
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
      await clickExactly('Back to converted script')
      expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
      expect((container.querySelector('input[aria-label="mock-enterprise-archive-state"]') as HTMLInputElement)?.value).toBe('review-state-preserved')
    })

    it.each([false, true])('retains the source after a late-edit save, including canonical read failure: %s', async failRead => {
      await openTrackedDraft()
      if (failRead) apiMock.getScriptAuthoring.mockRejectedValueOnce(new Error('Canonical read unavailable'))
      await clickExactly('mock-edited-while-saving')
      expect(archiveDraftSaves).toEqual(['saved-script-1'])
      expect(apiMock.getScriptAuthoring.mock.calls.some(call => call[0] === 'saved-script-1')).toBe(true)
      expect(onScriptSaved).toHaveBeenCalledWith(expect.objectContaining({ id: 'saved-script-1' }), { keepAuthoringOpen: true })
      expect((container.querySelector('input[aria-label="mock-enterprise-archive-state"]') as HTMLInputElement)?.value).toBe('review-state-preserved')
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })
      await clickExactly('Back to converted script')
      expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
      expect((container.querySelector('input[aria-label="mock-enterprise-archive-state"]') as HTMLInputElement)?.value).toBe('review-state-preserved')
    })

    it('goes back to the review when the save also asked to set up secrets, and opens them in the library', async () => {
      await openTrackedDraft()
      await clickExactly('mock-secrets-after-saving')
      expectBackOnTheReview()
      expect(document.body.querySelector('[role="dialog"][aria-modal="true"]')).toBeNull()
      await clickButton('mock-enterprise-archive-close')
      await clickButton('Script library')
      await vi.waitFor(() => expect(document.body.querySelector('[role="dialog"][aria-modal="true"]')?.textContent).toContain('Secret bindings'), { timeout: 5000 })
    })

    it('opens the secrets of each draft saved that way in turn', async () => {
      await openTrackedDraft()
      await clickExactly('mock-secrets-after-saving')
      await clickExactly('mock-enterprise-archive-open-second-tracked')
      expect(container.textContent).toContain('editor:Second Converted Draft')
      await clickExactly('mock-secrets-after-saving')
      expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
      expect(archiveDraftSaves).toEqual(['saved-script-1', 'saved-script-2'])

      // The dialog names the script it loads.
      apiMock.getScriptAuthoring.mockImplementation(async (id: string, projectId?: string) => authoringFixture(
        { name: id === 'saved-script-2' ? 'Second Converted Draft' : 'Converted Enterprise Script Archive Draft' }, id, projectId))
      await clickButton('mock-enterprise-archive-close')
      await clickButton('Script library')
      const dialogTitle = () => document.body.querySelector('[role="dialog"][aria-modal="true"] h3')?.textContent ?? ''
      await vi.waitFor(() => expect(dialogTitle()).toBe('Secret bindings · Converted Enterprise Script Archive Draft'), { timeout: 5000 })
      const close = () => Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="dialog"][aria-modal="true"] button')).find(button => button.textContent === 'Close')
      expect(close()).toBeTruthy()
      await act(async () => { close()!.click() })
      await vi.waitFor(() => expect(dialogTitle()).toBe('Secret bindings · Second Converted Draft'), { timeout: 5000 })
      await act(async () => { close()!.click() })
      await flushPromises()
      expect(document.body.querySelector('[role="dialog"][aria-modal="true"]')).toBeNull()
    })
  })

  it('returns JMeter import close actions to the create options shell', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await clickButton('Import')

    const jmeterButton = Array.from(container.querySelectorAll('button')).find(button => (button.getAttribute('aria-label') || button.textContent || '').includes('Import JMeter'))
    expect(jmeterButton).toBeTruthy()
    if (!jmeterButton) {
      return
    }

    await act(async () => {
      jmeterButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="jmeter-import"]')).not.toBeNull()
    expect(container.textContent).not.toContain('Back to Create Script')

    const closeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-jmeter-close'))
    expect(closeButton).toBeTruthy()
    if (!closeButton) {
      return
    }

    await act(async () => {
      closeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="jmeter-import"]')).toBeNull()
    expect(container.textContent).toContain('Create script')
    expect(container.textContent).toContain('Source-driven authoring')
    expect(container.textContent).not.toContain('Create a script')
    expect(container.textContent).toContain('Import Loadrunner Script Archive')
  })

  it('shows SOAP and Java-over-HTTP create options and routes them into the draft editor', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await clickButton('Create')
    await clickButton('Blank & assisted editors')

    expect(container.textContent).toContain('Blank & assisted editors')
    expect(container.textContent).toContain('Web services (SOAP)')
    expect(container.textContent).toContain('Java over HTTP')
    expect(container.textContent).toContain('embedded helper execution')

    const soapButton = container.querySelector<HTMLButtonElement>('button[aria-label="Open Web services (SOAP)"]')
    expect(soapButton).toBeTruthy()
    if (!soapButton) {
      return
    }
    expect(soapButton.textContent?.trim()).toBe('Open')

    await act(async () => {
      soapButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:blank')

    const closeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-close'))
    expect(closeButton).toBeTruthy()
    if (!closeButton) {
      return
    }

    await act(async () => {
      closeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    const createButtonAgain = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Script builder'))
    expect(createButtonAgain).toBeTruthy()
    if (!createButtonAgain) {
      return
    }

    await act(async () => {
      createButtonAgain.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await clickButton('Create')
    await clickButton('Blank & assisted editors')

    const javaButton = container.querySelector<HTMLButtonElement>('button[aria-label="Open Java over HTTP"]')
    expect(javaButton).toBeTruthy()
    if (!javaButton) {
      return
    }
    expect(javaButton.textContent?.trim()).toBe('Open')

    await act(async () => {
      javaButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
  })

  it('opens backend starter templates in the draft editor', async () => {
    apiMock.listAuthoringTemplates.mockResolvedValueOnce({
      templates: [{
        id: 'template-browser-canary',
        name: 'Browser Checkout Canary',
        protocol: 'browser',
        use_case: 'ci_smoke',
        description: 'Open checkout and prove the critical rendered path is alive.',
        script: {
          name: 'Browser Checkout Canary',
          version: '1.0.0',
          protocol: 'browser',
          config: { base_url: 'https://shop.example.com' },
          actions: [],
        },
        recommended_scenario: {
          duration: '90s',
          vusers: 1,
        },
      }],
      count: 1,
    })
    apiMock.listAuthoringComponents.mockResolvedValueOnce({
      components: [{
        id: 'component-browser-login',
        kind: 'login_transaction',
        name: 'Browser Login Transaction',
        protocols: ['browser'],
        summary: 'Browser login sequence with page-ready wait and post-login assertion.',
        tags: ['browser', 'login'],
      }],
      count: 1,
    })

    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await flushPromises()
    await clickButton('Create')

    expect(apiMock.listAuthoringTemplates).toHaveBeenCalledTimes(1)
    expect(apiMock.listAuthoringComponents).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('Starter templates')
    expect(container.textContent).toContain('Reusable blocks')
    await clickButton('Starter templates')
    expect(container.textContent).toContain('Browser Checkout Canary')

    await clickButton('Reusable blocks')
    expect(container.textContent).toContain('Browser Login Transaction')

    await clickButton('Starter templates')

    const templateButton = container.querySelector<HTMLButtonElement>('button[aria-label="Use Browser Checkout Canary"]')
    expect(templateButton).toBeTruthy()
    if (!templateButton) {
      return
    }
    expect(templateButton.textContent?.trim()).toBe('Use')

    await act(async () => {
      templateButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:Browser Checkout Canary')
  })

  it('composes a reusable block entry into the draft editor', async () => {
    apiMock.listAuthoringTemplates.mockResolvedValueOnce({ templates: [], count: 0 })
    apiMock.listAuthoringComponents.mockResolvedValueOnce({
      components: [{
        id: 'component-oauth-flow',
        kind: 'auth_flow',
        name: 'OAuth Bearer Token Flow',
        protocols: ['http', 'soap'],
        summary: 'Token acquisition with reusable Authorization header wiring.',
        tags: ['auth', 'oauth'],
        config: { http: { default_headers: { Authorization: 'Bearer {{var.access_token}}' } } },
        init: [{ name: 'Acquire Access Token', type: 'request', method: 'POST', target: '/oauth/token' }],
      }],
      count: 1,
    })

    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()
    await flushPromises()
    await clickButton('Create')
    await clickButton('Reusable blocks')

    expect(container.textContent).toContain('Reusable blocks')
    expect(container.textContent).toContain('OAuth Bearer Token Flow')

    const componentButton = container.querySelector<HTMLButtonElement>('button[aria-label="Compose OAuth Bearer Token Flow"]')
    expect(componentButton).toBeTruthy()
    if (!componentButton) {
      return
    }
    expect(componentButton.textContent?.trim()).toBe('Compose')

    await act(async () => {
      componentButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:OAuth Bearer Token Flow')
  })

  it('surfaces resumable authoring sessions and approves them through the backend gate', async () => {
    apiMock.listAuthoringSessions.mockResolvedValue({
      sessions: [{
        id: 'session-1',
        project_id: 'project-1',
        source: 'enterprise_script_archive',
        name: 'Migrated checkout review',
        status: 'ready',
        draft: {
          name: 'Migrated checkout review',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://checkout.example.com' },
          actions: [],
        },
        review_state: { approval_health_status: 'needs_review', pending_repairs: ['correlation'] },
        approval_ready: true,
        next_actions: ['Review validation warnings before promotion.'],
        blocking_health_inputs: [],
        created_at: '2026-05-18T13:00:00Z',
        updated_at: '2026-05-18T13:05:00Z',
        last_accessed_at: '2026-05-18T13:05:00Z',
      }],
      count: 1,
    })
    apiMock.approveAuthoringSession.mockResolvedValueOnce({
      session: { id: 'session-1', name: 'Migrated checkout review', status: 'approved' },
      script: {
        id: 'approved-script-1',
        name: 'Migrated checkout review',
        protocol: 'http',
        version: '1.0.0',
        created_at: '2026-05-18T13:06:00Z',
      },
      authoring_health: { score: 100, status: 'ready', inputs: [] },
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()
    await clickButton('Script library')

    expect(apiMock.listAuthoringSessions).toHaveBeenCalledWith('project-1')
    expect(container.textContent).toContain('Authoring Sessions')
    expect(container.textContent).toContain('Migrated checkout review')
    expect(container.textContent).toContain('Enterprise Script Archive')
    expect(container.textContent).toContain('Last approval: needs_review')
    expect(container.textContent).toContain('1 pending repair')
    expect(container.textContent).toContain('approval ready')
    expect(container.textContent).toContain('Review validation warnings before promotion.')

    const resumeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Resume'))
    expect(resumeButton).toBeTruthy()
    if (!resumeButton) {
      return
    }

    await act(async () => {
      resumeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:Migrated checkout review')

    const closeButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-close'))
    expect(closeButton).toBeTruthy()
    if (!closeButton) {
      return
    }

    await act(async () => {
      closeButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    const approveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Approve'))
    expect(approveButton).toBeTruthy()
    if (!approveButton) {
      return
    }

    await act(async () => {
      approveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.approveAuthoringSession).toHaveBeenCalledWith('session-1')
    expect(apiMock.listScripts).toHaveBeenCalledTimes(2)
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('script-id:approved-script-1')
    expect(container.textContent).toContain('Approved authoring session "Migrated checkout review". Reviewing the promoted script.')
  })

  it('surfaces authoring-session approval failures', async () => {
    apiMock.listAuthoringSessions.mockResolvedValue({
      sessions: [{
        id: 'session-1',
        project_id: 'project-1',
        source: 'enterprise_script_archive',
        name: 'Migrated checkout review',
        status: 'ready',
        draft: {
          name: 'Migrated checkout review',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://checkout.example.com' },
          actions: [],
        },
        approval_ready: true,
        blocking_health_inputs: [],
        created_at: '2026-05-18T13:00:00Z',
        updated_at: '2026-05-18T13:05:00Z',
      }],
      count: 1,
    })
    apiMock.approveAuthoringSession.mockRejectedValueOnce(new Error('approval gate failed'))

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()

    const approveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Approve'))
    expect(approveButton).toBeTruthy()
    if (!approveButton) {
      return
    }

    await act(async () => {
      approveButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    await flushPromises()

    expect(apiMock.approveAuthoringSession).toHaveBeenCalledWith('session-1')
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('approval gate failed')
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
  })

  it('surfaces authoring-session discard failures', async () => {
    apiMock.listAuthoringSessions.mockResolvedValue({
      sessions: [{
        id: 'session-1',
        project_id: 'project-1',
        source: 'enterprise_script_archive',
        name: 'Migrated checkout review',
        status: 'draft',
        draft: {
          name: 'Migrated checkout review',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://checkout.example.com' },
          actions: [],
        },
        created_at: '2026-05-18T13:00:00Z',
        updated_at: '2026-05-18T13:05:00Z',
      }],
      count: 1,
    })
    apiMock.deleteAuthoringSession.mockRejectedValueOnce(new Error('discard failed'))

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()
    await clickButton('Discard')
    await flushPromises()

    expect(apiMock.deleteAuthoringSession).toHaveBeenCalledWith('session-1')
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('discard failed')
    expect(container.textContent).toContain('Migrated checkout review')
  })

  it('disables authoring-session approval when backend health inputs block promotion', async () => {
    apiMock.listAuthoringSessions.mockResolvedValue({
      sessions: [{
        id: 'session-blocked',
        project_id: 'project-1',
        source: 'ai_generated',
        name: 'Generated checkout review',
        status: 'ready',
        draft: {
          name: 'Generated checkout review',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://checkout.example.com' },
          actions: [],
        },
        review_state: { approval_health_status: 'blocked' },
        approval_ready: false,
        blocking_health_inputs: ['ai_guardrails', 'replay_readiness'],
        next_actions: ['Attach AI provenance, diff review, validation, and replay evidence.', 'Run or repair replay readiness before promotion.'],
        created_at: '2026-05-18T13:00:00Z',
        updated_at: '2026-05-18T13:05:00Z',
        last_accessed_at: '2026-05-18T13:05:00Z',
      }],
      count: 1,
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()
    await clickButton('Script library')

    expect(container.textContent).toContain('Generated checkout review')
    expect(container.textContent).toContain('approval blocked')
    expect(container.textContent).toContain('Blocking inputs: ai_guardrails, replay_readiness')
    expect(container.textContent).toContain('Attach AI provenance, diff review, validation, and replay evidence.')

    const approveButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Approve'))
    expect(approveButton).toBeDefined()
    expect(approveButton?.disabled).toBe(true)
  })

  it('previews and applies guided correlation repairs for authoring sessions', async () => {
    apiMock.listAuthoringSessions.mockResolvedValue({
      sessions: [{
        id: 'session-1',
        project_id: 'project-1',
        source: 'har',
        name: 'HAR token repair',
        status: 'editing',
        draft: {
          name: 'HAR token repair',
          version: '1.0.0',
          protocol: 'http',
          config: { base_url: 'https://api.example.com' },
          actions: [
            { name: 'Get Token', method: 'GET', target: '/token' },
            { name: 'Submit Order', method: 'POST', target: '/orders', body: 'token=abc123' },
          ],
        },
        review_state: {},
        created_at: '2026-05-18T13:00:00Z',
        updated_at: '2026-05-18T13:05:00Z',
        last_accessed_at: '2026-05-18T13:05:00Z',
      }],
      count: 1,
    })
    apiMock.previewAuthoringCorrelation
      .mockResolvedValueOnce({
        session_id: 'session-1',
        applied: false,
        extractor: { name: 'order_token', source: 'body', type: 'jsonpath', expression: '$.token' },
        changes: [
          { kind: 'extractor_added', path: 'actions[0].extractors' },
          { kind: 'sample_replaced', path: 'actions[1].body', before: 'abc123', after: '{{var.order_token}}' },
        ],
        authoring_health: { score: 96, status: 'ready', inputs: [] },
      })
      .mockResolvedValueOnce({
        session_id: 'session-1',
        applied: true,
        extractor: { name: 'order_token', source: 'body', type: 'jsonpath', expression: '$.token' },
        changes: [
          { kind: 'extractor_added', path: 'actions[0].extractors' },
          { kind: 'sample_replaced', path: 'actions[1].body', before: 'abc123', after: '{{var.order_token}}' },
        ],
        authoring_health: { score: 96, status: 'ready', inputs: [] },
      })

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()
    await clickButton('Script library')

    expect(container.textContent).toContain('Guided Correlation Repair')
    expect(container.textContent).toContain('2 actions available')

    const producer = container.querySelector('select[aria-label="Correlation producer for HAR token repair"]') as HTMLSelectElement
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!
      setter.call(producer, '1')
      producer.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const previewButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Preview Repair'))
    expect(previewButton).toBeTruthy()
    if (!previewButton) {
      return
    }
    await act(async () => {
      previewButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.previewAuthoringCorrelation).toHaveBeenCalledWith('session-1', expect.objectContaining({
      name: 'correlated_value',
      expression: '$.token',
      found_action_index: 1,
      used_action_indexes: [2],
      replace_sample_value: true,
      apply: false,
    }))
    expect(container.textContent).toContain('Preview')
    expect(container.textContent).toContain('2 changes')
    expect(container.textContent).toContain('health ready · 96')
    expect(container.textContent).toContain('actions[1].body')

    const applyButton = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('Apply Repair'))
    expect(applyButton).toBeTruthy()
    if (!applyButton) {
      return
    }
    await act(async () => {
      applyButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    expect(apiMock.previewAuthoringCorrelation).toHaveBeenLastCalledWith('session-1', expect.objectContaining({
      name: 'correlated_value',
      apply: true,
    }))
    expect(container.textContent).toContain('Applied')
  })

  it('routes the merged sample import card into the profile-switchable sample surface', async () => {
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" />)
    })

    await flushPromises()

    await clickButton('Import')
    await flushPromises()

    const sampleImportButton = Array.from(container.querySelectorAll('button')).find(button => (button.getAttribute('aria-label') || button.textContent || '').includes('Request / Response Sample'))
    expect(sampleImportButton).toBeTruthy()
    if (!sampleImportButton) {
      return
    }

    await act(async () => {
      sampleImportButton.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })

    expect(container.querySelector('[data-testid="sample-import"]')).not.toBeNull()
    expect(container.textContent).toContain('sample-import:default')
  })

  it('clears the script library and ignores a late response after the project changes', async () => {
    const projectOne = deferred<{ scripts: Array<ReturnType<typeof scriptRecord>> }>()
    apiMock.listScripts.mockImplementation((projectId: string) => {
      if (projectId === 'project-1') return projectOne.promise
      return Promise.resolve({ scripts: [scriptRecord('script-2', 'Catalog Script', 'project-2')] })
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })
    expect(apiMock.listScripts).toHaveBeenCalledWith('project-1')

    projectState.activeProject = { id: 'project-2', name: 'Catalog', created_at: '', updated_at: '' }
    await act(async () => {
      root.render(<ScriptsPage />)
    })
    await flushPromises()

    expect(apiMock.listScripts).toHaveBeenCalledWith('project-2')
    expect(container.textContent).toContain('Catalog Script')
    expect(container.textContent).not.toContain('Checkout Late Script')

    await act(async () => {
      projectOne.resolve({ scripts: [scriptRecord('script-1', 'Checkout Late Script', 'project-1')] })
    })
    await flushPromises()

    expect(container.textContent).toContain('Catalog Script')
    expect(container.textContent).not.toContain('Checkout Late Script')
  })

  it('renders the script library as read-only when manage_scripts is denied', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({
      enabled: false,
      authenticated: true,
      resources: [
        {
          id: 'scripts_and_imports',
          name: 'Scripts, Imports, and Replay',
          description: '',
          operations: [{ id: 'manage_scripts', label: 'Manage scripts', allowed: false }],
        },
      ],
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })

    await flushPromises()

    expect(container.textContent).toContain('Existing Script')
    expect(container.textContent).not.toContain('+ Create Script')
    expect(container.textContent).not.toContain('Edit')
    expect(container.textContent).not.toContain('Delete')
    expect(container.textContent).toContain('Read-only')
    expect(container.textContent).not.toContain('Move to folder')
    expect(container.textContent).not.toContain('Move Selected')
  })

  it('loads the requested script when opened in edit mode from the parent route', async () => {
    apiMock.getScript.mockResolvedValueOnce({
      script: {
        id: 'script-42',
        name: 'Loaded Script',
        version: '2.0.0',
        protocol: 'http',
        config: { base_url: 'https://loaded.example.com' },
        actions: [],
      },
    })

    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" />)
    })

    await flushPromises()

    expect(apiMock.getScript).toHaveBeenCalledWith('script-42')
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.textContent).toContain('editor:Loaded Script')
    expect(container.textContent).toContain('script-id:script-42')
  })

  it('keeps the focus target after the route drops it', async () => {
    let resolveScript: (value: unknown) => void = () => {}
    apiMock.getScript.mockReturnValueOnce(new Promise(resolve => { resolveScript = resolve }))
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" initialEditTab="parameter-data" initialFocusedDataSourceName="orders" initialFocusedParameterName="order_id" />)
    })
    // The route echo drops the focus params before the script has loaded.
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" initialEditTab="parameter-data" />)
    })
    await act(async () => resolveScript({ script: { id: 'script-42', name: 'Loaded Script', version: '2.0.0', protocol: 'http', config: { base_url: 'https://loaded.example.com' }, actions: [] } }))
    await flushPromises()
    await act(async () => { await vi.dynamicImportSettled() })
    await flushPromises()
    const editor = container.querySelector('[data-testid="script-editor"]')
    expect(editor?.getAttribute('data-focus-dataset')).toBe('orders')
    expect(editor?.getAttribute('data-focus-parameter')).toBe('order_id')
  })

  it('drops a focus target whose script was left before it loaded', async () => {
    const pending: Record<string, (value: unknown) => void> = {}
    apiMock.getScript.mockImplementation((id: string) => new Promise(resolve => { pending[id] = resolve }))
    const loaded = (id: string) => ({ script: { id, name: `Script ${id}`, version: '1.0.0', protocol: 'http', config: { base_url: 'https://loaded.example.com' }, actions: [] } })
    const settle = async () => {
      await flushPromises()
      await act(async () => { await vi.dynamicImportSettled() })
      await flushPromises()
    }
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" initialFocusedDataSourceName="orders" />)
    })
    // Another script opens before script-42 loads, then script-42 is opened again by a plain link.
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-43" />)
    })
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" />)
    })
    await act(async () => {
      pending['script-42']?.(loaded('script-42'))
      pending['script-43']?.(loaded('script-43'))
    })
    await settle()
    expect(container.textContent).toContain('script-id:script-42')
    expect(container.querySelector('[data-testid="script-editor"]')?.getAttribute('data-focus-dataset')).toBe('')
  })

  it('numbers each focus request, so the same link followed again applies again', async () => {
    apiMock.getScript.mockImplementation(async (id: string) => ({ script: { id, name: `Script ${id}`, version: '1.0.0', protocol: 'http', config: { base_url: 'https://loaded.example.com' }, actions: [] } }))
    const settle = async () => {
      await flushPromises()
      await act(async () => { await vi.dynamicImportSettled() })
      await flushPromises()
    }
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" initialFocusedDataSourceName="orders" />)
    })
    await settle()
    const editor = () => container.querySelector('[data-testid="script-editor"]')
    expect(editor()?.getAttribute('data-focus-request')).toBe('1')
    // The route echo drops the params; the target stays on the loaded script.
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" />)
    })
    expect(editor()?.getAttribute('data-focus-request')).toBe('1')
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" initialFocusedDataSourceName="orders" />)
    })
    expect(editor()?.getAttribute('data-focus-dataset')).toBe('orders')
    expect(editor()?.getAttribute('data-focus-request')).toBe('2')
    // Leaving for another script and coming back with a link still gives a new number.
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-43" />)
    })
    await settle()
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" initialFocusedDataSourceName="orders" />)
    })
    await settle()
    expect(container.textContent).toContain('script-id:script-42')
    expect(editor()?.getAttribute('data-focus-request')).toBe('3')
  })

  it('reports each new focus target once it holds it, so the route can drop the one-shot params', async () => {
    let resolveScript: (value: unknown) => void = () => {}
    apiMock.getScript.mockReturnValueOnce(new Promise(resolve => { resolveScript = resolve }))
    const onFocusTargetTaken = vi.fn()
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" initialFocusedDataSourceName="orders" onFocusTargetTaken={onFocusTargetTaken} />)
    })
    // Reported as soon as the target is held, before the script has loaded, naming it.
    expect(onFocusTargetTaken).toHaveBeenCalledTimes(1)
    expect(onFocusTargetTaken).toHaveBeenCalledWith({ scriptId: 'script-42', dataSource: 'orders', parameter: undefined })
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" onFocusTargetTaken={onFocusTargetTaken} />)
    })
    await act(async () => resolveScript({ script: { id: 'script-42', name: 'Loaded Script', version: '2.0.0', protocol: 'http', config: { base_url: 'https://loaded.example.com' }, actions: [] } }))
    await flushPromises()
    expect(onFocusTargetTaken).toHaveBeenCalledTimes(1)
    // The same link followed again is a new request, reported again.
    await act(async () => {
      root.render(<ScriptsPage initialMode="edit" initialEditId="script-42" initialFocusedDataSourceName="orders" onFocusTargetTaken={onFocusTargetTaken} />)
    })
    expect(onFocusTargetTaken).toHaveBeenCalledTimes(2)
  })

  it('keeps a hosting page\'s editor open when the editor goes on with the saved script, as after a guided repair or Save and debug', async () => {
    apiMock.getScript.mockResolvedValue({
      script: { id: 'script-42', name: 'Loaded Script', version: '2.0.0', protocol: 'http', config: { base_url: 'https://loaded.example.com' }, actions: [] },
    })
    const onScriptSaved = vi.fn()
    // A scenario's "Review script" host closes the editor on a save unless
    // the page says to keep it open.
    function ReviewHost() {
      const [reviewing, setReviewing] = useState(true)
      return reviewing
        ? <ScriptsPage initialMode="edit" initialEditId="script-42" onScriptSaved={(script, handoff) => { onScriptSaved(script, handoff); if (!handoff?.keepAuthoringOpen) setReviewing(false) }} />
        : <p>Scenario draft</p>
    }
    const clickExactly = async (label: string) => {
      const button = Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === label)
      expect(button).toBeTruthy()
      await act(async () => { button!.click() })
      await flushPromises()
    }
    const editorOpen = () => vi.waitFor(() => expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull(), { timeout: 5000 })
    await act(async () => { root.render(<ReviewHost />) })
    await flushPromises()
    await editorOpen()

    await clickExactly('mock-save-keep-open')
    expect(onScriptSaved).toHaveBeenCalledTimes(1)
    expect(onScriptSaved).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'saved-script-1' }), { keepAuthoringOpen: true })
    expect(container.textContent).not.toContain('Scenario draft')
    await editorOpen()

    // A plain save hands the script back, and the host closes the editor.
    await clickExactly('mock-save')
    expect(onScriptSaved).toHaveBeenCalledTimes(2)
    expect(onScriptSaved).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'saved-script-1' }), undefined)
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.textContent).toContain('Scenario draft')
  })

  it('keeps an Import action in the populated library header and routes dropped VuGen folders to EnterpriseArchiveImport', async () => {
    apiMock.listScripts.mockResolvedValue({
      scripts: [scriptRecord('s1', 'Existing Flow', 'project-1')],
    })
    await act(async () => {
      root.render(<ScriptsPage />)
    })
    await flushPromises()

    const importBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.page-header button'))
      .find(button => button.textContent?.trim() === 'Import')
    expect(importBtn).toBeTruthy()
    await act(async () => { importBtn!.click() })
    await flushPromises()
    expect(container.textContent).toContain('OpenAPI / Swagger')

    await act(async () => { root.unmount() })
    await act(async () => {
      root = createRoot(container)
      root.render(<ScriptsPage />)
    })
    await flushPromises()
    const page = container.querySelector<HTMLElement>('.page')!
    const folder = {
      isFile: false,
      isDirectory: true,
      name: 'BB_BuyFlow_21OctRel',
      createReader: () => {
        let done = false
        return {
          readEntries: (resolve: (entries: unknown[]) => void) => {
            if (done) { resolve([]); return }
            done = true
            resolve([
              {
                isFile: true,
                isDirectory: false,
                name: 'BB_BuyFlow.usr',
                fullPath: '/BB_BuyFlow_21OctRel/BB_BuyFlow.usr',
                file: (cb: (file: File) => void) => cb(new File(['[General]\nType=Multi'], 'BB_BuyFlow.usr')),
              },
              {
                isFile: true,
                isDirectory: false,
                name: 'Action.c',
                fullPath: '/BB_BuyFlow_21OctRel/Action.c',
                file: (cb: (file: File) => void) => cb(new File(['Action(){}'], 'Action.c')),
              },
            ])
          },
        }
      },
    }
    const drop = new Event('drop', { bubbles: true, cancelable: true })
    Object.defineProperty(drop, 'dataTransfer', {
      value: { items: [{ kind: 'file', webkitGetAsEntry: () => folder, getAsFile: () => null }], files: [] },
    })
    await act(async () => { page.dispatchEvent(drop) })
    await act(async () => { await vi.dynamicImportSettled() })
    await flushPromises()

    await vi.waitFor(() => {
      expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()
    }, { timeout: 5000 })
  })

  it('routes an unpacked VuGen folder containing replay.har to enterprise archive instead of rejecting it as a mixed HAR drop', async () => {
    apiMock.listScripts.mockResolvedValue({ scripts: [] })
    await act(async () => { root.render(<ScriptsPage />) })
    await flushPromises()
    const page = container.querySelector<HTMLElement>('.page')!

    const folder = {
      isFile: false,
      isDirectory: true,
      name: 'BB_BuyFlow_21OctRel',
      fullPath: '/BB_BuyFlow_21OctRel',
      createReader: () => {
        let done = false
        return {
          readEntries: (cb: (entries: unknown[]) => void) => {
            if (done) {
              cb([])
              return
            }
            done = true
            cb([
              {
                isFile: true,
                isDirectory: false,
                name: 'BB_BuyFlow.usr',
                fullPath: '/BB_BuyFlow_21OctRel/BB_BuyFlow.usr',
                file: (callback: (file: File) => void) => callback(new File(['[General]\nType=Multi'], 'BB_BuyFlow.usr')),
              },
              {
                isFile: true,
                isDirectory: false,
                name: 'Action.c',
                fullPath: '/BB_BuyFlow_21OctRel/Action.c',
                file: (callback: (file: File) => void) => callback(new File(['Action(){}'], 'Action.c')),
              },
              {
                isFile: true,
                isDirectory: false,
                name: 'replay.har',
                fullPath: '/BB_BuyFlow_21OctRel/replay.har',
                file: (callback: (file: File) => void) => callback(new File(['{"log":{"entries":[]}}'], 'replay.har')),
              },
            ])
          },
        }
      },
    }
    const drop = new Event('drop', { bubbles: true, cancelable: true })
    Object.defineProperty(drop, 'dataTransfer', {
      value: { items: [{ kind: 'file', webkitGetAsEntry: () => folder, getAsFile: () => null }], files: [] },
    })
    await act(async () => { page.dispatchEvent(drop) })
    await act(async () => { await vi.dynamicImportSettled() })
    await flushPromises()

    await vi.waitFor(() => {
      expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()
    }, { timeout: 5000 })
    const alertText = container.querySelector('[role="alert"]')?.textContent || ''
    expect(alertText).not.toContain('Drop HAR captures on their own')
  })

  it('ignores OS junk files when a flat or folder drop contains HAR captures', async () => {
    apiMock.listScripts.mockResolvedValue({ scripts: [] })
    await act(async () => { root.render(<ScriptsPage />) })
    await flushPromises()
    let page = container.querySelector<HTMLElement>('.page')!

    const flatDrop = new Event('drop', { bubbles: true, cancelable: true })
    Object.defineProperty(flatDrop, 'dataTransfer', {
      value: {
        items: [],
        files: [
          new File(['junk'], '.DS_Store', { type: 'application/octet-stream' }),
          new File(['icon'], 'Icon\r', { type: 'application/octet-stream' }),
          new File(['{"log":{"entries":[]}}'], 'capture.har', { type: 'application/json' }),
        ],
      },
    })
    await act(async () => { page.dispatchEvent(flatDrop) })
    await act(async () => { await vi.dynamicImportSettled() })
    await flushPromises()

    await vi.waitFor(() => {
      expect(container.querySelector('[data-testid="protocol-import-har"]')).not.toBeNull()
    }, { timeout: 5000 })
    expect(container.querySelector('.settings-notice')?.textContent || '').not.toContain('Drop HAR captures on their own')

    await act(async () => { root.unmount() })
    await act(async () => {
      root = createRoot(container)
      root.render(<ScriptsPage />)
    })
    await flushPromises()
    page = container.querySelector<HTMLElement>('.page')!

    const harFolder = {
      isFile: false,
      isDirectory: true,
      name: 'Capture',
      fullPath: '/Capture',
      createReader: () => {
        let done = false
        return {
          readEntries: (cb: (entries: unknown[]) => void) => {
            if (done) {
              cb([])
              return
            }
            done = true
            cb([
              {
                isFile: true,
                isDirectory: false,
                name: '.DS_Store',
                fullPath: '/Capture/.DS_Store',
                file: (callback: (file: File) => void) => callback(new File(['junk'], '.DS_Store')),
              },
              {
                isFile: true,
                isDirectory: false,
                name: 'Icon\r',
                fullPath: '/Capture/Icon\r',
                file: (callback: (file: File) => void) => callback(new File(['icon'], 'Icon\r')),
              },
              {
                isFile: true,
                isDirectory: false,
                name: 'recording.har',
                fullPath: '/Capture/recording.har',
                file: (callback: (file: File) => void) => callback(new File(['{"log":{"entries":[]}}'], 'recording.har')),
              },
            ])
          },
        }
      },
    }
    const folderDrop = new Event('drop', { bubbles: true, cancelable: true })
    Object.defineProperty(folderDrop, 'dataTransfer', {
      value: { items: [{ kind: 'file', webkitGetAsEntry: () => harFolder, getAsFile: () => null }], files: [] },
    })
    await act(async () => { page.dispatchEvent(folderDrop) })
    await act(async () => { await vi.dynamicImportSettled() })
    await flushPromises()

    await vi.waitFor(() => {
      expect(container.querySelector('[data-testid="protocol-import-har"]')).not.toBeNull()
    }, { timeout: 5000 })
    expect(container.querySelector('.settings-notice')?.textContent || '').not.toContain('Drop HAR captures on their own')
  })

  it('retains JMeterImport and SampleScriptImport behind the draft editor via Back to JMeter import and Back to sample import', async () => {
    await act(async () => { root.render(<ScriptsPage initialMode="create-options" />) })
    await flushPromises()
    await clickButton('Import')

    const jmeterBtn = Array.from(container.querySelectorAll('button')).find(button => (button.getAttribute('aria-label') || button.textContent || '').includes('Import JMeter'))!
    await act(async () => { jmeterBtn.click() })
    await flushPromises()
    expect(container.querySelector('[data-testid="jmeter-import"]')).not.toBeNull()

    const jmeterEditBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-jmeter-edit'))!
    await act(async () => { jmeterEditBtn.click() })
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()

    await clickButton('Back to JMeter import')
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.querySelector('[data-testid="jmeter-import"]')).not.toBeNull()

    await act(async () => { root.unmount() })
    await act(async () => {
      root = createRoot(container)
      root.render(<ScriptsPage initialMode="create-options" />)
    })
    await flushPromises()
    await clickButton('Import')

    const sampleBtn = Array.from(container.querySelectorAll('button')).find(button => (button.getAttribute('aria-label') || button.textContent || '').includes('Request / Response Sample'))!
    await act(async () => { sampleBtn.click() })
    await flushPromises()
    expect(container.querySelector('[data-testid="sample-import"]')).not.toBeNull()

    const sampleInput = container.querySelector<HTMLInputElement>('input[aria-label="mock-sample-state"]')!
    await act(async () => {
      setInputValue(sampleInput, 'preserved-sample-body')
    })

    const sampleEditBtn = Array.from(container.querySelectorAll('button')).find(button => button.textContent?.includes('mock-sample-edit'))!
    await act(async () => { sampleEditBtn.click() })
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()

    await clickButton('Back to sample import')
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.querySelector('[data-testid="sample-import"]')).not.toBeNull()
    const restoredInput = container.querySelector<HTMLInputElement>('input[aria-label="mock-sample-state"]')!
    expect(restoredInput).toBe(sampleInput)
    expect(restoredInput.value).toBe('preserved-sample-body')
  })

  it('preserves Bruno return target, hidden BrunoImport state, and keepAuthoringOpen when saving a Bruno draft in Visual Editor', async () => {
    const onScriptSaved = vi.fn()
    await act(async () => {
      root.render(<ScriptsPage initialMode="create-options" onScriptSaved={onScriptSaved} />)
    })
    await flushPromises()
    await clickButton('Import')
    await clickButton('Bruno Collection')
    expect(container.querySelector('[data-testid="bruno-import"]')).not.toBeNull()

    const brunoInput = container.querySelector<HTMLInputElement>('input[aria-label="mock-bruno-state"]')!
    await act(async () => {
      setInputValue(brunoInput, 'preserved-bruno-state')
    })

    await clickButton('mock-bruno-edit')
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="bruno-import"]')).not.toBeNull()
    expect(container.textContent).toContain('Back to Bruno import')

    const plainSave = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'mock-save')
    expect(plainSave).toBeTruthy()
    await act(async () => { plainSave!.click() })
    await flushPromises()

    expect(onScriptSaved).toHaveBeenCalledWith(expect.objectContaining({ id: 'saved-script-1' }), { keepAuthoringOpen: true })
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="bruno-import"]')).not.toBeNull()
    expect(container.textContent).toContain('Back to Bruno import')
    await act(async () => { await new Promise(resolve => setTimeout(resolve, 0)) })

    await clickButton('Back to Bruno import')
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    const restoredInput = container.querySelector<HTMLInputElement>('input[aria-label="mock-bruno-state"]')!
    expect(restoredInput).toBe(brunoInput)
    expect(restoredInput.value).toBe('preserved-bruno-state')
  })

  it('registers a Return to scenario builder topbar action when onReturnToScenario is supplied', async () => {
    apiMock.listScripts.mockResolvedValue({
      scripts: [scriptRecord('s-ret', 'Return Script', 'project-1')],
      count: 1,
    })
    apiMock.getScriptAuthoring.mockResolvedValue(authoringFixture({ name: 'Return Script' }, 's-ret', 'project-1'))

    const onReturn = vi.fn()
    function TopbarActionsProbe() {
      const contribution = useActiveTopbarContribution()
      return (
        <div data-testid="scripts-topbar-probe">
          <span data-testid="topbar-title">{contribution?.title || ''}</span>
          {contribution?.secondaryActions?.map(action => (
            <button key={action.id} type="button" onClick={action.onClick}>{action.label}</button>
          ))}
        </div>
      )
    }

    await act(async () => root.render(
      <TopbarContributionProvider>
        <TopbarActionsProbe />
        <ScriptsPage initialMode="edit" initialEditId="s-ret" onReturnToScenario={onReturn} />
      </TopbarContributionProvider>,
    ))
    await flushPromises()

    expect(container.querySelector('[data-testid="topbar-title"]')?.textContent).toBe('Review script')
    const returnButton = Array.from(container.querySelectorAll('[data-testid="scripts-topbar-probe"] button'))
      .find(button => button.textContent === 'Return to scenario builder')
    expect(returnButton).toBeTruthy()
    await act(async () => { returnButton?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    expect(onReturn).toHaveBeenCalledTimes(1)
  })

  it('keeps unpermissioned scenario detours out of the standalone Script library', async () => {
    apiMock.getAuthEffectiveAccess.mockResolvedValueOnce({
      enabled: true,
      authenticated: true,
      resources: [{ id: 'authoring', operations: [{ id: 'manage_scripts', allowed: false }] }],
    })
    const onReturn = vi.fn()
    function TopbarTitleProbe() {
      const contribution = useActiveTopbarContribution()
      return <span data-testid="detour-title">{contribution?.title || ''}</span>
    }

    await act(async () => root.render(
      <TopbarContributionProvider>
        <TopbarTitleProbe />
        <ScriptsPage initialMode="edit" initialEditId="s-ret" onReturnToScenario={onReturn} />
      </TopbarContributionProvider>,
    ))
    await flushPromises()

    expect(container.querySelector('[data-testid="detour-title"]')?.textContent).toBe('Review script')
    expect(container.querySelector('[aria-label="Script authoring unavailable"]')).not.toBeNull()
    expect(container.textContent).not.toContain('Reusable scripts.')
  })

  it('opens StoredScriptSecretBindingsDialog immediately after Save & configure secrets during a prerequisite script detour', async () => {
    const onReturn = vi.fn()
    const onScriptSaved = vi.fn()
    apiMock.getScriptAuthoring.mockResolvedValueOnce(authoringFixture({
      name: 'Saved Script',
      actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
    }, 'saved-script-1', 'project-1'))
    await act(async () => root.render(
      <TopbarContributionProvider>
        <ScriptsPage
          initialMode="create-options"
          initialCreateWorkflow="start-new"
          onReturnToScenario={onReturn}
          onScriptSaved={onScriptSaved}
        />
      </TopbarContributionProvider>,
    ))
    await flushPromises()

    await clickButton('Blank & assisted editors')
    const openApiBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Open API Visual Editor"]')
    expect(openApiBtn).toBeTruthy()
    await act(async () => {
      openApiBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()

    await clickButton('mock-secrets-after-saving')
    await flushPromises()

    expect(onScriptSaved).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'saved-script-1' }),
      { keepAuthoringOpen: true },
    )
    expect(onReturn).not.toHaveBeenCalled()
    await vi.waitFor(() => {
      expect(document.body.querySelector('[role="dialog"][aria-modal="true"]')?.textContent).toContain('Secret bindings')
    }, { timeout: 5000 })
  })

  it('synchronizes open ScriptEditor baseline, rebound script, and secretStatusRevision after StoredScriptSecretBindingsDialog saves', async () => {
    const initialDef = {
      name: 'Saved Script',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: '' },
      actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
    }
    const reboundDef = {
      ...initialDef,
      actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.SHARED_LOGIN}}' } }],
    }
    const rev1 = authoringFixture(initialDef, 'saved-script-1', 'project-1', 'a')
    const rev2 = authoringFixture(reboundDef, 'saved-script-1', 'project-1', 'b')
    apiMock.getScriptAuthoring.mockResolvedValue(rev1)
    apiMock.getScriptSecretStatus.mockResolvedValue({
      script_id: 'saved-script-1',
      project_id: 'project-1',
      required: ['LOGIN_TOKEN'],
      configured: [],
      missing: ['LOGIN_TOKEN'],
      secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
      bindings: [{ name: 'LOGIN_TOKEN', configured: false, occurrence_count: 1, locations: ['/actions/0/headers/Authorization'] }],
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: true,
      },
    })
    apiMock.getProjectSecretStatuses.mockImplementation(async (_projectId: string, names: string[]) => ({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: names.map(name => ({ name, configured: false })),
    }))
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: [{ name: 'SHARED_LOGIN', provider: 'encrypted_database', writable: true }],
      count: 1,
    })
    apiMock.rebindScriptSecretReference.mockResolvedValueOnce({
      script: reboundDef,
      changed_locations: ['actions[0].headers.Authorization'],
      changed_count: 1,
    })
    apiMock.updateScript.mockResolvedValueOnce(savedAuthoringFixture(reboundDef, 'saved-script-1', 'project-1', 'b'))

    const onReturn = vi.fn()
    const onScriptSaved = vi.fn()
    await act(async () => root.render(
      <TopbarContributionProvider>
        <ScriptsPage
          initialMode="create-options"
          initialCreateWorkflow="start-new"
          onReturnToScenario={onReturn}
          onScriptSaved={onScriptSaved}
        />
      </TopbarContributionProvider>,
    ))
    await flushPromises()

    await clickButton('Blank & assisted editors')
    const openApiBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Open API Visual Editor"]')
    await act(async () => { openApiBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    await clickButton('mock-secrets-after-saving')
    await flushPromises()

    await vi.waitFor(() => {
      expect(document.body.querySelector('.script-secret-bindings-dialog select')).not.toBeNull()
    }, { timeout: 5000 })

    const select = document.body.querySelector<HTMLSelectElement>('.script-secret-bindings-dialog select')!
    await act(async () => { setSelectValue(select, 'SHARED_LOGIN') })
    const rebindBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Rebind and share')!
    expect(rebindBtn.disabled).toBe(false)
    await act(async () => { rebindBtn.click() })
    await flushPromises()

    await vi.waitFor(() => {
      const editorEl = container.querySelector('[data-testid="script-editor"]')
      expect(editorEl?.getAttribute('data-authoring-etag')).toBe(rev2.etag)
      expect(editorEl?.getAttribute('data-secret-rev')).toBe('1')
      expect(editorEl?.getAttribute('data-actions')).toContain('{{secret.SHARED_LOGIN}}')
    }, { timeout: 5000 })
  })

  it('preserves late user edits, needsReview, and created secrets while applying server rebind onto nextBaseline', async () => {
    const initialDef = {
      name: 'New Script',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: '' },
      actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
    }
    const reboundDef = {
      ...initialDef,
      actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.SHARED_LOGIN}}' } }],
    }
    const rev1 = authoringFixture(initialDef, 'saved-script-1', 'project-1', 'a')
    const rev2 = authoringFixture(reboundDef, 'saved-script-1', 'project-1', 'b')
    apiMock.getScriptAuthoring.mockResolvedValue(rev1)
    apiMock.getScriptSecretStatus.mockResolvedValue({
      script_id: 'saved-script-1',
      project_id: 'project-1',
      required: ['LOGIN_TOKEN'],
      configured: [],
      missing: ['LOGIN_TOKEN'],
      secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
      bindings: [{ name: 'LOGIN_TOKEN', configured: false, occurrence_count: 1, locations: ['/actions/0/headers/Authorization'] }],
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: true,
      },
    })
    apiMock.getProjectSecretStatuses.mockImplementation(async (_projectId: string, names: string[]) => ({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: names.map(name => ({ name, configured: false })),
    }))
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: [{ name: 'SHARED_LOGIN', provider: 'encrypted_database', writable: true }],
      count: 1,
    })
    apiMock.rebindScriptSecretReference.mockResolvedValueOnce({
      script: reboundDef,
      changed_locations: ['actions[0].headers.Authorization'],
      changed_count: 1,
    })
    apiMock.updateScript.mockResolvedValueOnce(savedAuthoringFixture(reboundDef, 'saved-script-1', 'project-1', 'b'))

    await act(async () => root.render(
      <TopbarContributionProvider>
        <ScriptsPage initialMode="create-options" initialCreateWorkflow="start-new" />
      </TopbarContributionProvider>,
    ))
    await flushPromises()

    await clickButton('Blank & assisted editors')
    const openApiBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Open API Visual Editor"]')
    await act(async () => { openApiBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    await clickButton('mock-secrets-with-later-edits')
    await flushPromises()

    await vi.waitFor(() => {
      expect(document.body.querySelector('.script-secret-bindings-dialog select')).not.toBeNull()
    }, { timeout: 5000 })

    const select = document.body.querySelector<HTMLSelectElement>('.script-secret-bindings-dialog select')!
    await act(async () => { setSelectValue(select, 'SHARED_LOGIN') })
    const rebindBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Rebind and share')!
    await act(async () => { rebindBtn.click() })
    await flushPromises()

    await vi.waitFor(() => {
      const editorEl = container.querySelector('[data-testid="script-editor"]')
      expect(editorEl?.getAttribute('data-authoring-etag')).toBe(rev2.etag)
      const rebasedDraftJson = editorEl?.getAttribute('data-retained-draft') || ''
      expect(rebasedDraftJson).toContain('Edited during save')
      expect(rebasedDraftJson).toContain('{{secret.SHARED_LOGIN}}')
      expect(rebasedDraftJson).not.toContain('{{secret.LOGIN_TOKEN}}')
      expect(editorEl?.getAttribute('data-retained-needs-review')).toBe('true')
      expect(editorEl?.getAttribute('data-retained-created-secrets')).toBe('LATE_SECRET')
    }, { timeout: 5000 })
  })

  it('opens archive Save & configure secrets on import review during a scenario detour without popping over create-options', async () => {
    const onReturn = vi.fn()
    await act(async () => root.render(
      <TopbarContributionProvider>
        <ScriptsPage initialMode="create-options" onReturnToScenario={onReturn} />
      </TopbarContributionProvider>,
    ))
    await flushPromises()

    await clickButton('Import')
    await clickButton('Import Loadrunner Script Archive')
    await vi.waitFor(() => expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull(), { timeout: 5000 })
    await clickButton('mock-enterprise-archive-open-tracked')
    expect(container.querySelector('[data-testid="script-editor"]')).not.toBeNull()

    await clickButton('mock-secrets-after-saving')
    await flushPromises()

    // In detour mode there is no Script library tab, so the dialog opens directly over the returned import surface.
    expect(container.querySelector('[data-testid="script-editor"]')).toBeNull()
    expect(container.querySelector('[data-testid="enterprise-archive-import"]')).not.toBeNull()
    await vi.waitFor(() => {
      expect(document.body.querySelector('[role="dialog"][aria-modal="true"]')?.textContent).toContain('Secret bindings')
    }, { timeout: 5000 })
  })

  it('preserves editingRetainedJsonText and marks retainedNeedsReview true across secret rebind without overwriting raw JSON', async () => {
    const initialDef = {
      name: 'New Script',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: '' },
      actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.LOGIN_TOKEN}}' } }],
    }
    const reboundDef = {
      ...initialDef,
      actions: [{ name: 'Login', type: 'request', target: '/', headers: { Authorization: 'Bearer {{secret.SHARED_LOGIN}}' } }],
    }
    const rev1 = authoringFixture(initialDef, 'saved-script-1', 'project-1', 'a')
    const rev2 = authoringFixture(reboundDef, 'saved-script-1', 'project-1', 'b')
    apiMock.getScriptAuthoring.mockResolvedValue(rev1)
    apiMock.getScriptSecretStatus.mockResolvedValue({
      script_id: 'saved-script-1',
      project_id: 'project-1',
      required: ['LOGIN_TOKEN'],
      configured: [],
      missing: ['LOGIN_TOKEN'],
      secrets: [{ name: 'LOGIN_TOKEN', configured: false }],
      bindings: [{ name: 'LOGIN_TOKEN', configured: false, occurrence_count: 1, locations: ['/actions/0/headers/Authorization'] }],
      capabilities: {
        provider: 'encrypted_database',
        writable: true,
        create_supported: true,
        replace_supported: true,
        source_secret_migration_policy_enabled: true,
      },
    })
    apiMock.getProjectSecretStatuses.mockImplementation(async (_projectId: string, names: string[]) => ({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: names.map(name => ({ name, configured: false })),
    }))
    apiMock.listProjectSecrets.mockResolvedValue({
      project_id: 'project-1',
      capabilities: { provider: 'encrypted_database', writable: true, create_supported: true, replace_supported: true },
      secrets: [{ name: 'SHARED_LOGIN', provider: 'encrypted_database', writable: true }],
      count: 1,
    })
    apiMock.rebindScriptSecretReference.mockResolvedValueOnce({
      script: reboundDef,
      changed_locations: ['actions[0].headers.Authorization'],
      changed_count: 1,
    })
    apiMock.updateScript.mockResolvedValueOnce(savedAuthoringFixture(reboundDef, 'saved-script-1', 'project-1', 'b'))

    await act(async () => root.render(
      <TopbarContributionProvider>
        <ScriptsPage initialMode="create-options" initialCreateWorkflow="start-new" />
      </TopbarContributionProvider>,
    ))
    await flushPromises()

    await clickButton('Blank & assisted editors')
    const openApiBtn = container.querySelector<HTMLButtonElement>('button[aria-label="Open API Visual Editor"]')
    await act(async () => { openApiBtn?.dispatchEvent(new MouseEvent('click', { bubbles: true })) })
    await flushPromises()
    await clickButton('mock-secrets-with-retained-json')
    await flushPromises()

    await vi.waitFor(() => {
      expect(document.body.querySelector('.script-secret-bindings-dialog select')).not.toBeNull()
    }, { timeout: 5000 })

    const select = document.body.querySelector<HTMLSelectElement>('.script-secret-bindings-dialog select')!
    await act(async () => { setSelectValue(select, 'SHARED_LOGIN') })
    const rebindBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('button')).find(button => button.textContent === 'Rebind and share')!
    await act(async () => { rebindBtn.click() })
    await flushPromises()

    await vi.waitFor(() => {
      const editorEl = container.querySelector('[data-testid="script-editor"]')
      expect(editorEl?.getAttribute('data-authoring-etag')).toBe(rev2.etag)
      expect(editorEl?.getAttribute('data-retained-json')).toBe('{"unapplied":')
      expect(editorEl?.getAttribute('data-retained-needs-review')).toBe('true')
      expect(editorEl?.getAttribute('data-retained-created-secrets')).toBe('JSON_SECRET')
    }, { timeout: 5000 })
  })

  it('displays hierarchical folder paths, searches by ref key and folder path, inspects rows in Details, and opens Edit on double-click', async () => {
    apiMock.listFolders.mockResolvedValueOnce({
      folders: [
        { id: 'folder-parent', name: 'Checkout', category: 'scripts', project_id: 'project-1' },
        { id: 'folder-child', name: 'API', parent_id: 'folder-parent', category: 'scripts', project_id: 'project-1' },
      ],
      count: 2,
    } as never)
    apiMock.listScripts.mockResolvedValueOnce({
      scripts: [
        {
          ...scriptRecord('script-nested', 'Order Placement', 'project-1'),
          ref_key: 'CHK-SCR-0099-v2',
          folder_id: 'folder-child',
          associated_releases: [{ id: 'rel-1', name: 'PI31' }],
        },
        {
          ...scriptRecord('script-other', 'Healthcheck Ping', 'project-1'),
          ref_key: 'HLT-SCR-0001-v1',
        },
      ],
      count: 2,
    })

    await act(async () => {
      root.render(<ScriptsPage />)
    })
    await flushPromises()

    const folderSelect = container.querySelector<HTMLSelectElement>('select.library-folder-filter')!
    expect(Array.from(folderSelect.options).map(option => option.textContent)).toContain('Checkout / API')
    expect(container.textContent).toContain('Checkout / API')

    const searchInput = container.querySelector<HTMLInputElement>('input[type="search"]')!
    await act(async () => { setInputValue(searchInput, 'CHK-SCR-0099-v2') })
    expect(container.textContent).toContain('Order Placement')
    expect(container.textContent).not.toContain('Healthcheck Ping')

    await act(async () => { setInputValue(searchInput, 'Checkout / API') })
    expect(container.textContent).toContain('Order Placement')

    const row = Array.from(container.querySelectorAll('tbody > tr')).find(candidate => candidate.textContent?.includes('Order Placement'))!
    await act(async () => {
      row.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    })
    await flushPromises()

    const rail = container.querySelector('[data-testid="script-library-right-rail"]')!
    expect(rail.textContent).toContain('CHK-SCR-0099-v2')
    expect(rail.textContent).toContain('Checkout / API')
    expect(rail.textContent).toContain('PI31')

    await act(async () => {
      row.dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))
    })
    await flushPromises()
    expect(apiMock.getScript).toHaveBeenCalledWith('script-nested')
  })
})

async function flushPromises() {
  await act(async () => {
    await Promise.resolve()
    await Promise.resolve()
  })
}

function scriptRecord(id: string, name: string, projectId: string) {
  return {
    id,
    name,
    project_id: projectId,
    protocol: 'http',
    version: '1.0.0',
    created_at: '2026-05-12T20:00:00Z',
    scenario_count: 0,
    associated_releases: [],
    scenario_run_releases: [],
    last_run_at: '',
  }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(next => {
    resolve = next
  })
  return { promise, resolve }
}

function setInputValue(input: HTMLInputElement, value: string) {
  const prototype = Object.getPrototypeOf(input) as HTMLInputElement
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set
  setter?.call(input, value)
  input.dispatchEvent(new Event('input', { bubbles: true }))
}

function setSelectValue(select: HTMLSelectElement, value: string) {
  const prototype = Object.getPrototypeOf(select) as HTMLSelectElement
  const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set
  setter?.call(select, value)
  select.dispatchEvent(new Event('change', { bubbles: true }))
}

async function clickButton(label: string) {
  const button = Array.from(document.querySelectorAll('button')).find(element => (['Create', 'Import', 'Record', 'Copy'].includes(label) ? element.querySelector('strong')?.textContent === label : element.getAttribute('aria-label') === label || element.textContent?.includes(label) || element.getAttribute('aria-label')?.includes(label)))
  expect(button).toBeTruthy()
  if (!button) {
    return
  }
  await act(async () => {
    button.dispatchEvent(new MouseEvent('click', { bubbles: true }))
  })
}
