// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import type { ScriptDefinition } from '../types/scripts'
import ImportIssueRuntimeEditor from './ImportIssueRuntimeEditor'
import { ImportSettingsProvider } from './ImportSettingsContext'
import { resetImportRuntimeFieldRequests } from './importRuntimeSettingsModel'
const mock = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('../hooks/apiClient', async original => ({ ...await original<typeof import('../hooks/apiClient')>(), request: mock.request }))
const FIELDS_ENDPOINT = '/scripts/import/settings/fields'
// The settings POSTs, leaving out the served field list requests.
const settingsCalls = () => mock.request.mock.calls.filter(([endpoint]) => !String(endpoint).startsWith(FIELDS_ENDPOINT))
afterEach(() => { resetImportRuntimeFieldRequests(); mock.request.mockReset() })

it('edits runtime differences in place with a selection-sensitive preview before applying', async () => {
 const script = { name: 'Draft', version: '1', protocol: 'http', config: { base_url: 'https://example.test', http: { receive_buffer_bytes: 100 } }, actions: [], metadata: { import: { preserved: { runtime_files: { 'default.cfg': { HTTP: { NetBufSize: '100' } } }, runtime_setting_dispositions: { 'default.cfg': { HTTP: { NetBufSize: { status: 'partial', parity_id: 'buffer', fields: ['config.http.receive_buffer_bytes'] } } } }, runtime_settings_parity: [{ id: 'buffer', area: 'HTTP', concept: 'Buffer', status: 'partial', fields: ['config.http.receive_buffer_bytes'], notes: 'Buffer handling differs' }] } } } } as ScriptDefinition
 const container = document.createElement('div'); const root = createRoot(container); const applied = vi.fn()
 const button = (label: string) => [...container.querySelectorAll('button')].find(b => b.textContent === label)!
 try {
  await act(async () => root.render(<ImportSettingsProvider script={script} disabled={false} onBusyChange={() => {}} onApplied={applied}><ImportIssueRuntimeEditor script={script} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.textContent).toContain('Buffer handling differs')
  expect(button('Edit Transport & connections here').compareDocumentPosition(container.querySelector('table')!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  await act(async () => button('Edit Transport & connections here').click())
  const input = container.querySelector('input')!
  const change = async (value: string) => act(async () => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value); input.dispatchEvent(new Event('input', { bubbles: true })) })
  await change('200')
  await act(async () => button('Preview Transport & connections changes').click())
  expect(settingsCalls()).toEqual([])
  expect(container.querySelector('[aria-label="Transport & connections change preview"]')?.textContent).toContain('100 → 200')
  await change('300')
  expect(button('Apply Transport & connections changes')).toBeUndefined()
  await act(async () => button('Preview Transport & connections changes').click())
  mock.request.mockResolvedValue({ script, findings: [], readiness: {}, secret_binding_requirements: [] })
  await act(async () => button('Apply Transport & connections changes').click())
  expect(JSON.parse(settingsCalls()[0][1].body).changes).toEqual([{ path: 'config.http.receive_buffer_bytes', value: 300 }])
  expect(applied).toHaveBeenCalledOnce()
 } finally { await act(async () => root.unmount()); mock.request.mockReset() }
})

const httpVersionDraft = (): ScriptDefinition => ({ name: 'Draft', version: '1', protocol: 'http', config: { base_url: 'https://example.test', http: { version: '1.1' } }, actions: [], metadata: { import: { preserved: { runtime_files: { 'default.cfg': { HTTP: { EnableHTTP2: '0' } } }, runtime_setting_dispositions: { 'default.cfg': { HTTP: { EnableHTTP2: { status: 'partial', parity_id: 'version', fields: ['config.http.version'] } } } }, runtime_settings_parity: [{ id: 'version', area: 'HTTP', concept: 'HTTP version', status: 'partial', fields: ['config.http.version'], notes: 'Version negotiation differs' }] } } } } as ScriptDefinition)

it('offers the served field options, as the Runtime tab does', async () => {
 const draft = httpVersionDraft()
 mock.request.mockImplementation(async (endpoint: string) => {
  if (endpoint.startsWith(FIELDS_ENDPOINT)) return { fields: [{ path: 'config.http.version', category: 'HTTP', group: 'transport_connections', type: 'select', options: ['1.1', '2', 'auto+h3', '3', '4'] }] }
  throw new Error(`unexpected ${endpoint}`)
 })
 const container = document.createElement('div'); const root = createRoot(container)
 try {
  await act(async () => root.render(<ImportSettingsProvider script={draft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={draft} migrationPending={false} /></ImportSettingsProvider>))
  expect(mock.request).toHaveBeenCalledWith(`${FIELDS_ENDPOINT}?protocol=http`)
  await act(async () => [...container.querySelectorAll('button')].find(b => b.textContent === 'Edit Transport & connections here')!.click())
  const options = [...container.querySelectorAll<HTMLOptionElement>('select option')].map(option => option.value)
  expect(options).toContain('4')
 } finally { await act(async () => root.unmount()) }
})

it('applies the chosen TLS range from the TLS-only editor', async () => {
 const draft: ScriptDefinition = { name: 'Draft', version: '1', protocol: 'http', config: { base_url: 'https://example.test' }, actions: [] }
 mock.request.mockImplementation(async (endpoint: string) => {
  if (endpoint.startsWith(FIELDS_ENDPOINT)) throw new Error('offline')
  return { script: draft, findings: [], readiness: {}, secret_binding_requirements: [] }
 })
 const container = document.createElement('div'); const root = createRoot(container); const applied = vi.fn()
 const button = (label: string) => [...container.querySelectorAll('button')].find(b => b.textContent === label)!
 const choose = async (select: HTMLSelectElement, value: string) => act(async () => { select.value = value; select.dispatchEvent(new Event('change', { bubbles: true })) })
 try {
  await act(async () => root.render(<ImportSettingsProvider script={draft} disabled={false} onBusyChange={() => {}} onApplied={applied}><ImportIssueRuntimeEditor script={draft} migrationPending={false} tlsOnly /></ImportSettingsProvider>))
  await act(async () => button('Edit Security, proxy & auth here').click())
  const [minimum, maximum] = [...container.querySelectorAll<HTMLSelectElement>('select')]
  await choose(minimum, '1.2')
  await choose(maximum, '1.3')
  await act(async () => button('Preview Security, proxy & auth changes').click())
  await act(async () => button('Apply Security, proxy & auth changes').click())
  const [endpoint, init] = settingsCalls()[0]
  expect(endpoint).toBe('/scripts/import/settings')
  expect(JSON.parse(init.body)).toMatchObject({ category: 'security_proxy_auth', changes: [{ path: 'config.http.tls.min_version', value: '1.2' }, { path: 'config.http.tls.max_version', value: '1.3' }] })
  expect(applied).toHaveBeenCalledOnce()
 } finally { await act(async () => root.unmount()) }
})

it('excludes unset or unused source entries from Settings that differ and notes the excluded count', async () => {
 const draft = {
  name: 'Draft',
  version: '1',
  protocol: 'http',
  config: { base_url: 'https://example.test', http: { receive_buffer_bytes: 100 } },
  actions: [],
  metadata: {
   import: {
    preserved: {
     runtime_files: {
      'default.cfg': {
       HTTP: { NetBufSize: '100', AnalogMode: '0', SaveSnapshotResources: '1' },
      },
     },
     runtime_setting_dispositions: {
      'default.cfg': {
       HTTP: {
        NetBufSize: { status: 'mapped', source_state: 'explicit', parity_id: 'http_receive_buffer', fields: ['config.http.receive_buffer_bytes'] },
        AnalogMode: { status: 'non_applicable', source_state: 'unset_or_unused', reason: 'disabled_feature', note: 'Explicitly disabled in the source.' },
        SaveSnapshotResources: { status: 'non_applicable', source_state: 'unset_or_unused', reason: 'disabled_feature', parity_id: 'runtime_snapshot_resources', fields: ['config.results.message_detail.include_resources'], note: 'Dormant without EnableSnapshotsInReplay.' },
       },
      },
     },
     runtime_settings_parity: [
      { id: 'http_receive_buffer', area: 'HTTP', concept: 'Receive buffer', status: 'partial', source_state: 'explicit', fields: ['config.http.receive_buffer_bytes'], notes: 'Buffer size differs' },
      { id: 'runtime_snapshot_resources', area: 'Diagnostics', concept: 'Snapshot resources', status: 'non_applicable', source_state: 'unset_or_unused', fields: ['config.results.message_detail.include_resources'] },
     ],
    },
   },
  },
 } as ScriptDefinition
 mock.request.mockRejectedValue(new Error('offline'))
 const container = document.createElement('div')
 const root = createRoot(container)
 try {
  await act(async () => root.render(<ImportSettingsProvider script={draft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={draft} migrationPending={false} /></ImportSettingsProvider>))
  const tableText = container.querySelector('table')?.textContent || ''
  expect(tableText).toContain('Buffer size differs')
  expect(tableText).not.toContain('AnalogMode')
  expect(tableText).not.toContain('SaveSnapshotResources')
  expect(container.textContent).toContain('2 source entries not set or unused in the source files were excluded (no replay impact)')
 } finally {
  await act(async () => root.unmount())
 }
})

it('handles singular unused entries and legacy runtime_non_applicable rollup notes without undercounting', async () => {
 mock.request.mockRejectedValue(new Error('offline'))
 const container = document.createElement('div')
 const root = createRoot(container)
 try {
  const singularDraft = {
   name: 'Singular',
   version: '1',
   protocol: 'http',
   config: { base_url: 'https://example.test' },
   actions: [],
   metadata: {
    import: {
     preserved: {
      runtime_files: { 'default.cfg': { HTTP: { AnalogMode: '0' } } },
      runtime_setting_dispositions: {
       'default.cfg': {
        HTTP: { AnalogMode: { status: 'non_applicable', source_state: 'unset_or_unused', reason: 'disabled_feature', note: 'Disabled.' } },
       },
      },
      runtime_settings_parity: [],
     },
    },
   },
  } as ScriptDefinition
  await act(async () => root.render(<ImportSettingsProvider script={singularDraft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={singularDraft} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.textContent).toContain('1 source entry not set or unused in the source files was excluded (no replay impact)')

  const countedRollupDraft = {
   name: 'CountedRollup',
   version: '1',
   protocol: 'http',
   config: { base_url: 'https://example.test' },
   actions: [],
   metadata: {
    import: {
     preserved: {
      runtime_settings_parity: [
       { id: 'runtime_non_applicable', area: 'Runtime Settings', concept: 'Inert source rows', status: 'non_applicable', notes: '12 source rows are recording provenance or disabled controls.' },
      ],
     },
    },
   },
  } as ScriptDefinition
  await act(async () => root.render(<ImportSettingsProvider script={countedRollupDraft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={countedRollupDraft} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.textContent).toContain('12 source entries not set or unused in the source files were excluded (no replay impact)')

  const uncountedRollupDraft = {
   name: 'UncountedRollup',
   version: '1',
   protocol: 'http',
   config: { base_url: 'https://example.test' },
   actions: [],
   metadata: {
    import: {
     preserved: {
      runtime_settings_parity: [
       { id: 'runtime_non_applicable', area: 'Runtime Settings', concept: 'Inert source rows', status: 'non_applicable', notes: 'Inert source rows.' },
      ],
     },
    },
   },
  } as ScriptDefinition
  await act(async () => root.render(<ImportSettingsProvider script={uncountedRollupDraft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={uncountedRollupDraft} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.textContent).toContain('Unused or not-set source settings with no replay impact were excluded.')

  // Multi-alias dormant source keys merged onto one path count both excluded source entries, and promoted dormant entries appear in Settings that differ instead of excluded.
  const mergedAliasAndPromotedDraft = {
   name: 'MergedAndPromoted',
   version: '1',
   protocol: 'http',
   config: {
    base_url: 'https://example.test',
    results: { message_detail: { mode: 'errors', include_resources: true } },
   },
   actions: [],
   metadata: {
    import: {
     preserved: {
      runtime_files: {
       'default.cfg': {
        'Browser Emulation': { CheckNewerVersions: '1', CheckForNewerPages: '1' },
        WEB: { SaveSnapshotResources: '1' },
       },
      },
      runtime_setting_dispositions: {
       'default.cfg': {
        'Browser Emulation': {
         CheckNewerVersions: { status: 'non_applicable', source_state: 'unset_or_unused', reason: 'disabled_feature', parity_id: 'browser_check_newer_versions', fields: ['config.browser_emulation.cache.check_newer_versions'] },
         CheckForNewerPages: { status: 'non_applicable', source_state: 'unset_or_unused', reason: 'disabled_feature', parity_id: 'browser_check_newer_versions', fields: ['config.browser_emulation.cache.check_newer_versions'] },
        },
        WEB: {
         SaveSnapshotResources: { status: 'non_applicable', source_state: 'unset_or_unused', reason: 'disabled_feature', parity_id: 'runtime_snapshot_resources', fields: ['config.results.message_detail.include_resources'] },
        },
       },
      },
      runtime_settings_parity: [
       { id: 'browser_check_newer_versions', area: 'Browser Emulation', concept: 'Check newer versions', status: 'non_applicable', fields: ['config.browser_emulation.cache.check_newer_versions'] },
       { id: 'runtime_snapshot_resources', area: 'Diagnostics', concept: 'Snapshot resources', status: 'partial', fields: ['config.results.message_detail.include_resources'], notes: 'Enabled on draft; review resource capture.' },
      ],
     },
    },
   },
  } as ScriptDefinition
  await act(async () => root.render(<ImportSettingsProvider script={mergedAliasAndPromotedDraft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={mergedAliasAndPromotedDraft} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.querySelector('table')?.textContent || '').toContain('Enabled on draft; review resource capture.')
  expect(container.textContent).toContain('2 source entries not set or unused in the source files were excluded (no replay impact)')

  // Multiline values inside a single dormant entry count as 1 entry, and a malformed "0 source rows" rollup falls back to non-numeric wording.
  const multilineSingleDraft = {
   name: 'MultilineSingle',
   version: '1',
   protocol: 'http',
   config: { base_url: 'https://example.test' },
   actions: [],
   metadata: {
    import: {
     preserved: {
      runtime_files: { 'default.cfg': { HTTP: { MultilineUnused: 'first\nsecond\nthird' } } },
      runtime_setting_dispositions: {
       'default.cfg': {
        HTTP: { MultilineUnused: { status: 'non_applicable', source_state: 'unset_or_unused', reason: 'disabled_feature', note: 'Disabled.' } },
       },
      },
      runtime_settings_parity: [],
     },
    },
   },
  } as ScriptDefinition
  await act(async () => root.render(<ImportSettingsProvider script={multilineSingleDraft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={multilineSingleDraft} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.textContent).toContain('1 source entry not set or unused in the source files was excluded (no replay impact)')

  const zeroRollupDraft = {
   name: 'ZeroRollup',
   version: '1',
   protocol: 'http',
   config: { base_url: 'https://example.test' },
   actions: [],
   metadata: {
    import: {
     preserved: {
      runtime_settings_parity: [
       { id: 'runtime_non_applicable', area: 'Runtime Settings', concept: 'Inert source rows', status: 'non_applicable', notes: '0 source rows were recorded.' },
      ],
     },
    },
   },
  } as ScriptDefinition
  await act(async () => root.render(<ImportSettingsProvider script={zeroRollupDraft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={zeroRollupDraft} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.textContent).toContain('Unused or not-set source settings with no replay impact were excluded.')

  const overflowRollupDraft = {
   name: 'OverflowRollup',
   version: '1',
   protocol: 'http',
   config: { base_url: 'https://example.test' },
   actions: [],
   metadata: {
    import: {
     preserved: {
      runtime_settings_parity: [
       { id: 'runtime_non_applicable', area: 'Runtime Settings', concept: 'Inert source rows', status: 'non_applicable', notes: '999999999999999999999999999999999999999999 source rows were recorded.' },
      ],
     },
    },
   },
  } as ScriptDefinition
  await act(async () => root.render(<ImportSettingsProvider script={overflowRollupDraft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={overflowRollupDraft} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.textContent).toContain('Unused or not-set source settings with no replay impact were excluded.')
  expect(container.textContent).not.toContain('Infinity')
 } finally {
  await act(async () => root.unmount())
 }
})

it('says unused entries block the import under a non-applicable block policy', async () => {
 mock.request.mockRejectedValue(new Error('offline'))
 const entry = { id: 'analog', area: 'HTTP', concept: 'Analog mode', status: 'non_applicable' }
 const draft = { name: 'Blocked', version: '1', protocol: 'http', config: { base_url: 'https://example.test' }, actions: [], metadata: { import: { preserved: { runtime_settings_parity: [entry], runtime_settings_migration_readiness: { score_pct: 100, blocked: true, blocking_statuses: ['non_applicable'], blocking_settings: [entry] } } } } } as unknown as ScriptDefinition
 const container = document.createElement('div'); const root = createRoot(container)
 try {
  await act(async () => root.render(<ImportSettingsProvider script={draft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={draft} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.textContent).toContain('1 unused or not-set source entry blocks this import because the selected policy treats non-applicable settings as blockers: HTTP / Analog mode.')
  expect(container.textContent).toContain('the unused entries named above block this import')
  expect(container.textContent).not.toContain('no replay impact')
  expect(container.textContent).not.toContain('No individual runtime differences were supplied')
 } finally { await act(async () => root.unmount()) }
})

it('leaves keys of an unselected runtime profile out of the settings that differ', async () => {
 mock.request.mockRejectedValue(new Error('offline'))
 const draft = { name: 'Profiles', version: '1', protocol: 'http', config: { base_url: 'https://example.test' }, actions: [], metadata: { import: { preserved: { runtime_files: { 'default.cfg': { HTTP: { Kept: '1' } }, 'other.cfg': { HTTP: { Unselected: '2' } } }, runtime_setting_dispositions: { 'default.cfg': { HTTP: { Kept: { status: 'compatibility_only' } } } } } } } } as ScriptDefinition
 const container = document.createElement('div'); const root = createRoot(container)
 try {
  await act(async () => root.render(<ImportSettingsProvider script={draft} disabled={false} onBusyChange={() => {}} onApplied={vi.fn()}><ImportIssueRuntimeEditor script={draft} migrationPending={false} /></ImportSettingsProvider>))
  expect(container.querySelector('table')?.textContent).toContain('Kept')
  expect(container.textContent).not.toContain('Unselected')
 } finally { await act(async () => root.unmount()) }
})
