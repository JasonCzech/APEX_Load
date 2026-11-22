// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { DeviceCapture } from '../hooks/api/deviceCaptureApi'
import DeviceCapturePanel from './DeviceCapturePanel'
import { ApiError } from '../hooks/apiClient'
import { useNavigationGuardRunner } from '../hooks/NavigationGuardProvider'
import { NavigationGuardProvider } from '../hooks/NavigationGuardRoot'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const agent = vi.hoisted(() => ({
  getState: vi.fn(),
  start: vi.fn(),
  stop: vi.fn(),
  qrCode: vi.fn(),
  startTransaction: vi.fn(),
  endTransaction: vi.fn(),
  addNote: vi.fn(),
  previewConversion: vi.fn(),
  exportHAR: vi.fn(),
  attest: vi.fn(),
}))

vi.mock('../hooks/api/deviceCaptureApi', () => ({
  deviceCaptureApi: () => ({ ...agent }),
  attestDeviceCaptureImport: (...args: unknown[]) => agent.attest(...args),
}))

const connection = { origin: 'http://127.0.0.1:27777', token: 't', session_id: 's', paired_at: '' }

function capture(overrides: Partial<DeviceCapture> = {}): DeviceCapture {
  return {
    session_id: 'cap-1', name: 'iPad', status: 'recording', host: '192.168.1.20', port: 8888,
    username: 'apexload', password: 'abcd-efgh-jkmn-pqrs', setup_url: 'http://192.168.1.20:8888/',
    ca_url: 'http://192.168.1.20:8888/apexload-ca.crt', started_at: '2026-10-15T00:00:00Z',
    request_count: 3, last_host: 'acme.my.salesforce.com', filtered_requests: 2, last_filtered_host: 'apple.com',
    open_transactions: [], ...overrides,
  }
}

const script = {
  name: 'iPad', version: '1', protocol: 'http',
  actions: [{ name: 'limits', type: 'request', method: 'GET', target: '/services/data/v66.0/limits' }],
}

describe('DeviceCapturePanel', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    vi.useFakeTimers()
    Object.values(agent).forEach(fn => fn.mockReset())
    URL.createObjectURL = vi.fn(() => 'blob:qr')
    URL.revokeObjectURL = vi.fn()
    agent.qrCode.mockResolvedValue(new Blob(['<svg/>'], { type: 'image/svg+xml' }))
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    vi.useRealTimers()
  })

  const button = (label: string) =>
    Array.from(container.querySelectorAll('button')).find(b => b.textContent === label) as HTMLButtonElement

  const prepare = async (commit = vi.fn(), onImported = vi.fn()) => {
    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: capture({ status: 'stopped' }) })
    agent.previewConversion.mockResolvedValue({ scripts: [script] })
    agent.attest.mockImplementation(async () => ({ scripts: [{ ...script, project_id: 'p1', metadata: { import: { preserved: { server_import_attestation_v1: `token-${agent.attest.mock.calls.length}` } } } }] }))
    await act(async () => root.render(<DeviceCapturePanel connection={connection} projectId="p1" folderId="f1" commitGenericImportBatch={commit} onImported={onImported} />))
    await act(async () => button('Convert to script').click())
    return { commit, onImported }
  }

  it('retains the original folder, project and token after response loss, including a later validation error', async () => {
    const { commit } = await prepare()
    commit.mockRejectedValueOnce(new Error('response lost'))
    await act(async () => button('Save to script library').click())
    expect(button('Convert to script').disabled).toBe(true)
    expect(button('Start device capture').disabled).toBe(true)
    const original = JSON.parse(JSON.stringify(commit.mock.calls[0][0]))

    await act(async () => root.render(<DeviceCapturePanel connection={connection} projectId="p2" folderId="f2" commitGenericImportBatch={commit} />))
    expect(button('Save to script library').disabled).toBe(true)
    expect(container.textContent).toContain('A save is pending in project p1')
    await act(async () => root.render(<DeviceCapturePanel connection={connection} projectId="p1" folderId="f2" commitGenericImportBatch={commit} />))
    commit.mockRejectedValueOnce(new ApiError('folder not found', 404))
    await act(async () => button('Save to script library').click())
    expect(button('Convert to script').disabled).toBe(true)
    commit.mockResolvedValueOnce({ scripts: [{ id: 'stored', name: 'iPad' }], count: 1 })
    await act(async () => button('Save to script library').click())
    expect(commit.mock.calls.map(call => call[0])).toEqual([original, original, original])
    expect(agent.attest).toHaveBeenCalledTimes(1)
    expect(button('Saved').disabled).toBe(true)
  })

  it('retries the controller save after re-pairing the Recording Agent', async () => {
    const { commit } = await prepare()
    commit.mockRejectedValueOnce(new Error('response lost'))
    await act(async () => button('Save to script library').click())
    const original = commit.mock.calls[0][0]
    await act(async () => root.render(<DeviceCapturePanel connection={{ ...connection, session_id: 'new-pairing', token: 'new-token' }} projectId="p1" commitGenericImportBatch={commit} />))
    expect(button('Save to script library').disabled).toBe(false)
    commit.mockResolvedValueOnce({ scripts: [{ id: 'stored', name: 'iPad' }], count: 1 })
    await act(async () => button('Save to script library').click())
    expect(commit.mock.calls[1][0]).toEqual(original)
    expect(agent.attest).toHaveBeenCalledTimes(1)
  })

  it.each(['project', 'project round trip', 'agent'] as const)('discards an attestation after its %s changes before submission', async change => {
    const { commit } = await prepare()
    let resolve!: (value: unknown) => void
    agent.attest.mockImplementationOnce(() => new Promise(yes => { resolve = yes }))
    await act(async () => button('Save to script library').click())
    await act(async () => root.render(<DeviceCapturePanel connection={change === 'agent' ? { ...connection, token: 'rotated' } : connection} projectId={change.startsWith('project') ? 'p2' : 'p1'} commitGenericImportBatch={commit} />))
    if (change === 'project round trip') await act(async () => root.render(<DeviceCapturePanel connection={connection} projectId="p1" commitGenericImportBatch={commit} />))
    await act(async () => resolve({ scripts: [script] }))
    expect(commit).not.toHaveBeenCalled()
    expect(container.querySelector('[data-testid="device-capture-review"]')).toBeNull()
  })

  it('does not publish a successful pending save into a newly selected project', async () => {
    const { commit, onImported } = await prepare()
    let resolve!: (value: unknown) => void
    commit.mockImplementationOnce(() => new Promise(yes => { resolve = yes }))
    await act(async () => button('Save to script library').click())
    await act(async () => root.render(<DeviceCapturePanel connection={connection} projectId="p2" commitGenericImportBatch={commit} onImported={onImported} />))
    await act(async () => resolve({ scripts: [{ id: 'stored', name: 'iPad' }], count: 1 }))
    expect(onImported).not.toHaveBeenCalled()
    expect(container.textContent).toContain('saved in project p1')
    expect(container.querySelector('[data-testid="device-capture-review"]')).toBeNull()
  })

  it('retries an exact expired request to recover a committed receipt', async () => {
    const { commit } = await prepare()
    agent.attest.mockResolvedValueOnce({ scripts: [script], import_draft_expires_at: new Date(Date.now() + 1000).toISOString() })
    commit.mockRejectedValueOnce(new Error('response lost'))
    await act(async () => button('Save to script library').click())
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    commit.mockResolvedValueOnce({ scripts: [{ id: 'stored', name: 'iPad' }], count: 1 })
    await act(async () => button('Save to script library').click())
    expect(commit.mock.calls[1][0]).toEqual(commit.mock.calls[0][0])
    expect(agent.attest).toHaveBeenCalledTimes(1)
  })

  it.each(['expired', 'first validation'] as const)('requires an explicit new conversion after a definite %s rejection', async rejection => {
    const { commit } = await prepare()
    commit.mockRejectedValueOnce(new ApiError(rejection === 'expired'
      ? 'imported script 1 draft is invalid or expired; run the conversion again'
      : 'folder not found', rejection === 'expired' ? 409 : 404))
    await act(async () => button('Save to script library').click())
    const originalId = commit.mock.calls[0][0].operation_id
    const staleNotice = container.querySelector<HTMLElement>('[data-testid="device-capture-stale"]')
    expect(staleNotice).not.toBeNull()
    expect(staleNotice!.textContent).toBe('This draft cannot be saved as-is. Run Convert to script again before saving.')
    expect(staleNotice!.textContent).not.toContain('Conversion options changed.')
    expect(button('Save to script library').disabled).toBe(true)
    expect(button('Convert to script').disabled).toBe(false)
    await act(async () => button('Convert to script').click())
    commit.mockResolvedValueOnce({ scripts: [{ id: 'stored', name: 'iPad' }], count: 1 })
    await act(async () => button('Save to script library').click())
    expect(commit.mock.calls[1][0].operation_id).not.toBe(originalId)
    expect(agent.attest).toHaveBeenCalledTimes(2)
  })

  it('can retry a pre-submission attestation failure without creating a save operation', async () => {
    const { commit } = await prepare()
    agent.attest.mockRejectedValueOnce(new Error('attestation unavailable'))
    await act(async () => button('Save to script library').click())
    expect(commit).not.toHaveBeenCalled()
    expect(button('Convert to script').disabled).toBe(false)
    commit.mockResolvedValueOnce({ scripts: [{ id: 'stored', name: 'iPad' }], count: 1 })
    await act(async () => button('Save to script library').click())
    expect(commit).toHaveBeenCalledTimes(1)
  })

  it('starts a capture, shows the device setup and counts, then converts and saves', async () => {
    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: null })
    agent.start.mockResolvedValue({ capture: capture() })
    const commit = vi.fn()
    const onImported = vi.fn()
    await act(async () => root.render(
      <DeviceCapturePanel connection={connection} projectId="p1" folderId="f1" commitGenericImportBatch={commit} onImported={onImported} />,
    ))
    expect((container.querySelector('select') as HTMLSelectElement).value).toBe('192.168.1.20')

    await act(async () => button('Start device capture').click())
    expect(agent.start).toHaveBeenCalledWith({ name: 'Device capture', address: '192.168.1.20', include_hosts: [] })
    expect(container.textContent).not.toContain('abcd-efgh-jkmn-pqrs')
    expect(container.querySelector('[data-testid="device-capture-password"]')?.textContent).toContain('••••••••')
    expect(button('Show password').getAttribute('aria-pressed')).toBe('false')
    expect(container.querySelector('[data-testid="device-capture-android-note"]')?.textContent).toContain('network_security_config')
    await act(async () => button('Show password').click())
    expect(container.textContent).toContain('abcd-efgh-jkmn-pqrs')
    expect(button('Hide password').getAttribute('aria-pressed')).toBe('true')
    expect(container.querySelector('img')?.getAttribute('src')).toBe('blob:qr')
    expect(container.querySelector('[data-testid="device-capture-count"]')?.textContent)
      .toBe('3 requests recorded from the device (latest: acme.my.salesforce.com); 2 left out by the host filter (latest: apple.com)')

    // The counts refresh while the capture runs.
    agent.getState.mockResolvedValue({ interfaces: [], capture: capture({ request_count: 5 }) })
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    expect(container.querySelector('[data-testid="device-capture-count"]')?.textContent).toContain('5 requests')

    agent.stop.mockResolvedValue({ capture: capture({ status: 'stopped', password: '', request_count: 5, warnings: ['Transaction "Login" was closed automatically'] }) })
    await act(async () => button('Stop capture').click())
    expect(container.textContent).toContain('set Configure Proxy back to Off')
    expect(container.textContent).toContain('Transaction "Login" was closed automatically')
    expect(container.querySelector('img')).toBeNull()

    agent.previewConversion.mockResolvedValue({ scripts: [script], warnings: ['The Salesforce sign-in runs in init (13 steps)'] })
    await act(async () => button('Convert to script').click())
    expect(agent.previewConversion).toHaveBeenCalledWith('cap-1', {
      name: 'iPad',
      parameterize: false,
      http_version_mode: 'upgrade',
    })
    expect(container.querySelector('[data-testid="device-capture-review"]')?.textContent).toContain('/services/data/v66.0/limits')

    // A save whose response is lost is retried with the same batch id.
    agent.attest.mockImplementation(async () => ({ scripts: [{ ...script, folder_id: 'f1', metadata: { import: { preserved: { server_import_attestation_v1: `issued-${agent.attest.mock.calls.length}` } } } }] }))
    commit.mockRejectedValueOnce(new Error('the batch save failed'))
    await act(async () => button('Save to script library').click())
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('the batch save failed')
    commit.mockResolvedValueOnce({ scripts: [{ id: 's1', name: 'iPad' }], count: 1 })
    await act(async () => button('Save to script library').click())
    expect(agent.attest).toHaveBeenCalledWith([script], 'p1')
    expect(commit).toHaveBeenCalledTimes(2)
    const [first, second] = commit.mock.calls.map(call => call[0])
    expect(second).toMatchObject({ folder_id: 'f1', source_profile: 'browser_recorder' })
    expect(second.operation_id).toBe(first.operation_id)
    expect(second).toEqual(first)
    expect(agent.attest).toHaveBeenCalledTimes(1)
    expect(onImported).toHaveBeenCalledWith({ scripts: [{ id: 's1', name: 'iPad' }] })
    expect(button('Saved').disabled).toBe(true)
  })

  it('takes the recording profile selected in the Studio to the agent', async () => {
    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: null })
    const profile = { id: 'mobile', name: 'Mobile app', background_requests: ['telemetry/upload'] }
    await act(async () => root.render(
      <DeviceCapturePanel connection={connection} commitGenericImportBatch={vi.fn()} recordingProfile={profile} />,
    ))
    expect(container.querySelector('[data-testid="device-capture-profile"]')?.textContent).toContain('Mobile app')
    agent.start.mockResolvedValue({ capture: capture() })
    await act(async () => button('Start device capture').click())
    expect(agent.start).toHaveBeenLastCalledWith(expect.objectContaining({ recording_profile: profile }))
  })

  it('follows the network, says when the agent goes quiet, and notes kept credentials', async () => {
    const a = { name: 'en0', address: '192.168.1.20' }
    const b = { name: 'en1', address: '10.0.0.5' }
    agent.getState.mockResolvedValue({ interfaces: [a, b], capture: null })
    await act(async () => root.render(
      <DeviceCapturePanel connection={connection} commitGenericImportBatch={vi.fn()} />,
    ))
    const select = container.querySelector('select') as HTMLSelectElement
    await act(async () => {
      select.value = b.address
      select.dispatchEvent(new Event('change', { bubbles: true }))
    })
    agent.start.mockResolvedValue({ capture: capture({ host: b.address }) })
    await act(async () => button('Start device capture').click())
    expect(agent.start).toHaveBeenLastCalledWith(expect.objectContaining({ address: b.address }))
    expect(agent.start.mock.lastCall?.[0]).not.toHaveProperty('recording_profile')

    // The agent stops answering mid-capture.
    agent.getState.mockRejectedValue(new Error('Failed to fetch'))
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('stopped answering')

    // It answers again after the workstation left the en1 network.
    agent.getState.mockResolvedValue({ interfaces: [a], capture: capture({ host: b.address, status: 'stopped', password: '' }) })
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    expect(container.querySelector('[role="alert"]')).toBeNull()
    expect((container.querySelector('select') as HTMLSelectElement).value).toBe(a.address)
    await act(async () => button('Start device capture').click())
    expect(agent.start).toHaveBeenLastCalledWith(expect.objectContaining({ address: a.address }))

    // That capture ends; the conversion keeps the credentials it found.
    agent.getState.mockResolvedValue({ interfaces: [a], capture: capture({ status: 'stopped', password: '' }) })
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    agent.previewConversion.mockResolvedValue({
      scripts: [script], warnings: [],
      secret_binding_requirements: [
        { label: 'Authorization request header', destination_value_preserved: true },
        { label: 'Request body', destination_value_preserved: true },
        { label: 'Request body', destination_value_preserved: true },
      ],
    })
    await act(async () => button('Convert to script').click())
    const credentialsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(t => t.textContent?.includes('Credentials'))!
    await act(async () => credentialsTab.click())
    expect(credentialsTab.getAttribute('aria-selected')).toBe('true')
    const credsPanel = document.getElementById(credentialsTab.getAttribute('aria-controls')!)
    expect(credsPanel?.hidden).toBe(false)
    expect(container.querySelector('[data-testid="device-capture-credentials"]')?.textContent)
      .toContain('3 recorded credentials as recorded (Authorization request header, Request body)')
  })

  it('forwards scrubSensitive with or without a recording profile and reports scrubbed credentials accurately', async () => {
    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: null })
    agent.start.mockResolvedValue({ capture: capture({ status: 'stopped', password: '' }) })
    await act(async () => root.render(
      <DeviceCapturePanel connection={connection} commitGenericImportBatch={vi.fn()} scrubSensitive />,
    ))
    expect(container.querySelector('[data-testid="device-capture-profile"]')).toBeNull()
    expect(container.querySelector('[data-testid="device-capture-scrub"]')?.textContent)
      .toContain('Sensitive credentials and headers will be replaced with project secret placeholders')

    await act(async () => button('Start device capture').click())
    expect(agent.start).toHaveBeenLastCalledWith({
      name: 'Device capture',
      address: '192.168.1.20',
      include_hosts: [],
      recording_profile: { id: 'scrub-sensitive', name: 'Scrub credentials', scrub_sensitive: true },
    })

    agent.previewConversion.mockResolvedValue({
      scripts: [script],
      warnings: [],
      secret_binding_requirements: [
        { label: 'Authorization request header', destination_value_preserved: false },
        { label: 'Request body' },
      ],
    })
    await act(async () => button('Convert to script').click())
    const credentialsTab = Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]'))
      .find(t => t.textContent?.includes('Credentials'))!
    await act(async () => credentialsTab.click())
    expect(credentialsTab.getAttribute('aria-selected')).toBe('true')
    const credsPanel = document.getElementById(credentialsTab.getAttribute('aria-controls')!)
    expect(credsPanel?.hidden).toBe(false)
    const credentialNotice = container.querySelector('[data-testid="device-capture-credentials"]')?.textContent || ''
    expect(credentialNotice).toContain('The script replaced 2 recorded credentials with project secret placeholders (Authorization request header, Request body)')
    expect(credentialNotice).not.toContain('keeps 2 recorded credentials as recorded')

    // Unchecking scrubSensitive overrides a profile that defaulted to scrub_sensitive: true.
    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: null })
    const scrubbingProfile = { id: 'strict-mobile', name: 'Strict mobile', scrub_sensitive: true }
    await act(async () => root.render(
      <DeviceCapturePanel
        connection={connection}
        commitGenericImportBatch={vi.fn()}
        recordingProfile={scrubbingProfile}
        scrubSensitive={false}
      />,
    ))
    await act(async () => { await Promise.resolve() })
    expect(container.querySelector('[data-testid="device-capture-profile"]')?.textContent).toContain('Strict mobile')
    expect(container.querySelector('[data-testid="device-capture-scrub"]')).toBeNull()
    agent.start.mockResolvedValue({ capture: capture() })
    await act(async () => button('Start device capture').click())
    expect(agent.start).toHaveBeenLastCalledWith(expect.objectContaining({
      recording_profile: { id: 'strict-mobile', name: 'Strict mobile', scrub_sensitive: false },
    }))
  })

  it('guards unsaved converted device capture drafts and pending saves until saved', async () => {
    const leave = vi.fn()
    function LeaveButton() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(leave)}>Leave capture</button>
    }
    const commit = vi.fn()
    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: capture({ status: 'stopped' }) })
    agent.previewConversion.mockResolvedValue({ scripts: [script] })
    agent.attest.mockImplementation(async () => ({
      scripts: [{ ...script, project_id: 'p1', metadata: { import: { preserved: { server_import_attestation_v1: 'token-1' } } } }],
    }))

    await act(async () => root.render(
      <NavigationGuardProvider>
        <LeaveButton />
        <DeviceCapturePanel connection={connection} projectId="p1" folderId="f1" commitGenericImportBatch={commit} />
      </NavigationGuardProvider>,
    ))

    // Before converting, navigation is unblocked.
    await act(async () => button('Leave capture').click())
    expect(leave).toHaveBeenCalledTimes(1)

    // Converting marks DeviceCapturePanel dirty and blocks navigation.
    await act(async () => button('Convert to script').click())
    await act(async () => button('Leave capture').click())
    expect(leave).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).toContain('Device capture review has work that is not saved yet')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Keep editing')!.click()
    })

    // A lost save response leaves pendingSave non-null, so navigation stays guarded.
    commit.mockRejectedValueOnce(new Error('response lost'))
    await act(async () => button('Save to script library').click())
    await act(async () => button('Leave capture').click())
    expect(leave).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).toContain('Device capture review has work that is not saved yet')
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Keep editing')!.click()
    })

    // Completing the save clears the guard.
    commit.mockResolvedValueOnce({ scripts: [{ id: 'stored', name: 'iPad' }], count: 1 })
    await act(async () => button('Save to script library').click())
    await act(async () => button('Leave capture').click())
    expect(leave).toHaveBeenCalledTimes(2)

    // Converting again and choosing "Discard changes" on a non-unmounting action genuinely clears the unsaved review.
    await act(async () => button('Convert to script').click())
    expect(container.querySelector('[data-testid="device-capture-review"]')).not.toBeNull()
    await act(async () => button('Leave capture').click())
    expect(leave).toHaveBeenCalledTimes(2)
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    expect(leave).toHaveBeenCalledTimes(3)
    expect(container.querySelector('[data-testid="device-capture-review"]')).toBeNull()
    await act(async () => button('Leave capture').click())
    expect(leave).toHaveBeenCalledTimes(4)
  })

  it('ignores in-flight convert() and save() settlements after Discard changes without resurrecting state or surfacing stale errors', async () => {
    const leave = vi.fn()
    const onImported = vi.fn()
    function LeaveButton() {
      const runner = useNavigationGuardRunner()
      return <button type="button" onClick={() => runner.runGuarded(leave)}>Leave capture</button>
    }
    const commit = vi.fn()
    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: capture({ status: 'stopped' }) })
    agent.previewConversion.mockResolvedValueOnce({ scripts: [script] })
    agent.attest.mockImplementation(async () => ({
      scripts: [{ ...script, project_id: 'p1', metadata: { import: { preserved: { server_import_attestation_v1: 'token-1' } } } }],
    }))

    await act(async () => root.render(
      <NavigationGuardProvider>
        <LeaveButton />
        <DeviceCapturePanel connection={connection} projectId="p1" folderId="f1" commitGenericImportBatch={commit} onImported={onImported} />
      </NavigationGuardProvider>,
    ))

    // 1) Seed an unsaved preview, then start a new convert() in flight and Discard changes before it settles!
    await act(async () => button('Convert to script').click())
    expect(container.querySelector('[data-testid="device-capture-review"]')).not.toBeNull()

    let rejectInFlightConvert!: (reason?: unknown) => void
    agent.previewConversion.mockImplementationOnce(() => new Promise((_yes, no) => { rejectInFlightConvert = no }))
    await act(async () => { button('Convert to script').click() })
    await act(async () => button('Leave capture').click())
    expect(leave).not.toHaveBeenCalled()
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    expect(leave).toHaveBeenCalledTimes(1)
    expect(container.querySelector('[data-testid="device-capture-review"]')).toBeNull()

    await act(async () => { rejectInFlightConvert(new Error('stale convert failed')) })
    expect(container.querySelector('[data-testid="device-capture-review"]')).toBeNull()
    expect(container.querySelector('[role="alert"]')).toBeNull()

    // Also test a late-resolving convert() after Discard changes:
    agent.previewConversion.mockResolvedValueOnce({ scripts: [script] })
    await act(async () => button('Convert to script').click())
    let resolveInFlightConvert!: (value: unknown) => void
    agent.previewConversion.mockImplementationOnce(() => new Promise(yes => { resolveInFlightConvert = yes }))
    await act(async () => { button('Convert to script').click() })
    await act(async () => button('Leave capture').click())
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    expect(leave).toHaveBeenCalledTimes(2)
    await act(async () => { resolveInFlightConvert({ scripts: [script] }) })
    expect(container.querySelector('[data-testid="device-capture-review"]')).toBeNull()

    // 2) Convert again, start save() in flight, and Discard changes before commitGenericImportBatch settles!
    agent.previewConversion.mockResolvedValueOnce({ scripts: [script] })
    await act(async () => button('Convert to script').click())

    let rejectInFlightSave!: (reason?: unknown) => void
    commit.mockImplementationOnce(() => new Promise((_yes, no) => { rejectInFlightSave = no }))
    await act(async () => { button('Save to script library').click() })
    await act(async () => button('Leave capture').click())
    expect(leave).toHaveBeenCalledTimes(2)
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    expect(leave).toHaveBeenCalledTimes(3)
    expect(container.querySelector('[data-testid="device-capture-review"]')).toBeNull()

    // Late save rejection must NOT resurrect pendingSave or surface a stale error alert
    await act(async () => { rejectInFlightSave(new Error('stale save timeout')) })
    expect(container.querySelector('[data-testid="device-capture-review"]')).toBeNull()
    expect(container.querySelector('[role="alert"]')).toBeNull()
    expect(container.textContent).not.toContain('previous save has not been confirmed')
    expect(onImported).not.toHaveBeenCalled()

    // A late save resolution after Discard changes publishes durable scripts with stayInImportReview: true
    // while keeping the discarded review UI closed and clean
    agent.previewConversion.mockResolvedValueOnce({ scripts: [script] })
    await act(async () => button('Convert to script').click())
    let resolveInFlightSave!: (value: unknown) => void
    commit.mockImplementationOnce(() => new Promise(yes => { resolveInFlightSave = yes }))
    await act(async () => { button('Save to script library').click() })
    await act(async () => button('Leave capture').click())
    await act(async () => {
      Array.from(document.body.querySelectorAll('button')).find(b => b.textContent === 'Discard changes')!.click()
    })
    expect(leave).toHaveBeenCalledTimes(4)
    await act(async () => { resolveInFlightSave({ scripts: [{ id: 'stored', name: 'iPad' }], count: 1, warnings: ['Pool relink needed'] }) })
    expect(onImported).toHaveBeenCalledWith(expect.objectContaining({
      stayInImportReview: true,
      scripts: [{ id: 'stored', name: 'iPad' }],
      warnings: ['Pool relink needed'],
    }))
    expect(container.querySelector('[data-testid="device-capture-review"]')).toBeNull()
    expect(container.querySelector('[role="alert"]')).toBeNull()
  })

  it('announces device counts in a polite status region only when counts or hosts change across 2s polls (R-19)', async () => {
    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: capture() })
    await act(async () => root.render(
      <DeviceCapturePanel connection={connection} projectId="p1" commitGenericImportBatch={vi.fn()} />,
    ))

    const liveStatus = container.querySelector('[data-testid="device-capture-live-status"]')!
    expect(liveStatus.getAttribute('role')).toBe('status')
    expect(liveStatus.getAttribute('aria-live')).toBe('polite')
    expect(liveStatus.getAttribute('aria-atomic')).toBe('true')
    expect(liveStatus.textContent).toBe(
      '3 requests recorded from the device (latest: acme.my.salesforce.com); 2 left out by the host filter (latest: apple.com)',
    )
    expect(container.querySelector('[data-testid="device-capture-count"]')?.getAttribute('role')).toBeNull()

    const mutations: MutationRecord[] = []
    const observer = new MutationObserver(records => {
      mutations.push(...records)
    })
    observer.observe(liveStatus, { childList: true, characterData: true, subtree: true })

    try {
      // Unchanged counts/hosts across repeated 2s polls (even with a new object/open_transactions) emit zero mutations
      agent.getState.mockResolvedValue({
        interfaces: [{ name: 'en0', address: '192.168.1.20' }],
        capture: capture({ open_transactions: ['Login'] }),
      })
      await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
      await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
      expect(mutations).toHaveLength(0)

      // Changing request_count emits a live-region update once
      agent.getState.mockResolvedValue({
        interfaces: [{ name: 'en0', address: '192.168.1.20' }],
        capture: capture({ request_count: 5, last_host: 'checkout.example.com' }),
      })
      await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
      expect(mutations.length).toBeGreaterThan(0)
      expect(liveStatus.textContent).toBe(
        '5 requests recorded from the device (latest: checkout.example.com); 2 left out by the host filter (latest: apple.com)',
      )
    } finally {
      observer.disconnect()
    }
  })

  it('masks device password by default, copies raw secret when hidden, toggles reveal, and resets on session/password/stop change', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText },
    })

    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: capture() })
    await act(async () => root.render(
      <DeviceCapturePanel connection={connection} projectId="p1" commitGenericImportBatch={vi.fn()} />,
    ))

    // Hidden by default, Copy still copies raw password
    expect(container.textContent).not.toContain('abcd-efgh-jkmn-pqrs')
    expect(container.querySelector('[data-testid="device-capture-password"]')?.textContent).toContain('••••••••')
    expect(button('Show password').getAttribute('aria-pressed')).toBe('false')
    await act(async () => button('Copy').click())
    expect(writeText).toHaveBeenCalledWith('abcd-efgh-jkmn-pqrs')

    // Reveal stays open across same-session count polls
    await act(async () => button('Show password').click())
    expect(container.textContent).toContain('abcd-efgh-jkmn-pqrs')
    expect(button('Hide password').getAttribute('aria-pressed')).toBe('true')
    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: capture({ request_count: 6 }) })
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    expect(container.textContent).toContain('abcd-efgh-jkmn-pqrs')

    // Password change resets reveal to hidden
    agent.getState.mockResolvedValue({
      interfaces: [{ name: 'en0', address: '192.168.1.20' }],
      capture: capture({ session_id: 'cap-2', password: 'next-device-secret' }),
    })
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    expect(container.textContent).not.toContain('next-device-secret')
    expect(button('Show password').getAttribute('aria-pressed')).toBe('false')

    // Reveal again, then stop + restart resets reveal
    await act(async () => button('Show password').click())
    expect(container.textContent).toContain('next-device-secret')
    agent.stop.mockResolvedValue({ capture: capture({ session_id: 'cap-2', status: 'stopped', password: '' }) })
    await act(async () => button('Stop capture').click())
    agent.start.mockResolvedValue({ capture: capture({ session_id: 'cap-3', password: 'third-device-secret' }) })
    await act(async () => button('Start device capture').click())
    expect(container.textContent).not.toContain('third-device-secret')
    expect(button('Show password').getAttribute('aria-pressed')).toBe('false')

    // Empty password omits Password row, Show password, and Copy controls
    agent.getState.mockResolvedValue({
      interfaces: [{ name: 'en0', address: '192.168.1.20' }],
      capture: capture({ session_id: 'cap-4', password: '' }),
    })
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    expect(container.querySelector('[data-testid="device-capture-password"]')).toBeNull()
    expect(button('Show password')).toBeUndefined()
    expect(button('Copy')).toBeUndefined()
  })

  it('reports capture stages and rechecks preview expiry when unhidden (hidden true -> false)', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(Date.parse('2026-11-22T12:00:00Z'))
    const onStageChange = vi.fn()
    try {
      agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: capture({ status: 'stopped' }) })
      agent.previewConversion.mockResolvedValue({
        scripts: [script],
        warnings: [],
        import_draft_expires_at: '2026-11-22T12:05:00Z',
      })

      await act(async () => root.render(
        <DeviceCapturePanel connection={connection} projectId="p1" hidden={false} onStageChange={onStageChange} commitGenericImportBatch={vi.fn()} />,
      ))
      expect(onStageChange).toHaveBeenLastCalledWith('review')

      await act(async () => button('Convert to script').click())
      expect(button('Save to script library').disabled).toBe(false)

      // Hide while returning from ScriptEditor and advance past draft expiry.
      await act(async () => root.render(
        <DeviceCapturePanel connection={connection} projectId="p1" hidden={true} onStageChange={onStageChange} commitGenericImportBatch={vi.fn()} />,
      ))
      expect(container.querySelector<HTMLElement>('[data-testid="device-capture-panel"]')!.hidden).toBe(true)

      vi.setSystemTime(Date.parse('2026-11-22T12:06:00Z'))
      await act(async () => root.render(
        <DeviceCapturePanel connection={connection} projectId="p1" hidden={false} onStageChange={onStageChange} commitGenericImportBatch={vi.fn()} />,
      ))
      expect(container.querySelector<HTMLElement>('[data-testid="device-capture-panel"]')!.hidden).toBe(false)
      expect(button('Save to script library').disabled).toBe(true)
      expect(container.querySelector('.rec-review-header [role="alert"]')?.textContent).toContain(
        'This converted script draft has expired. Run Convert to script again before saving.',
      )
    } finally {
      vi.useRealTimers()
    }
  })

  it('threads HTTPVersionModeField and Parameterize inputs, marks stale conversion on option change, surfaces correlation badges, and renders stale notice above active tabs', async () => {
    const commit = vi.fn().mockResolvedValue({ scripts: [{ id: 's-opt', name: 'iPad' }], count: 1 })
    agent.getState.mockResolvedValue({
      interfaces: [{ name: 'en0', address: '192.168.1.20' }],
      capture: capture({ status: 'stopped', request_count: 3 }),
    })
    agent.previewConversion
      .mockResolvedValueOnce({
        scripts: [script],
        warnings: ['Check correlation before running'],
        correlations: [
          { name: 'csrf_token', found_in_seq: 1, used_in_seqs: [2], pre_applied: true },
          { name: 'order_id', found_in_seq: 2, used_in_seqs: [3], review_action: 'manual_review_required' },
        ],
        secret_binding_requirements: [{
          id: 'dev-sec-1',
          kind: 'bearer_token',
          path: '/actions/0/headers/Authorization',
          label: 'Device bearer token',
          suggested_name: 'DEVICE_TOKEN',
          required: true,
        }],
      })
      .mockResolvedValueOnce({
        scripts: [{ ...script, actions: [...script.actions] }],
        warnings: [],
        correlations: [],
        secret_binding_requirements: [],
      })

    await act(async () => root.render(
      <DeviceCapturePanel connection={connection} projectId="p1" hidden={false} commitGenericImportBatch={commit} />,
    ))

    const httpSelect = container.querySelector<HTMLSelectElement>('select[aria-labelledby]')!
    expect(httpSelect).not.toBeNull()
    const paramCheckbox = Array.from(container.querySelectorAll<HTMLLabelElement>('label'))
      .find(l => l.textContent?.includes('Parameterize inputs'))!
      .querySelector<HTMLInputElement>('input[type="checkbox"]')!

    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(window.HTMLSelectElement.prototype, 'value')!.set!
      setter.call(httpSelect, 'exact')
      httpSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    await act(async () => {
      paramCheckbox.click()
    })

    await act(async () => button('Convert to script').click())
    expect(agent.previewConversion).toHaveBeenNthCalledWith(1, 'cap-1', {
      name: 'iPad',
      parameterize: true,
      http_version_mode: 'exact',
    })

    // Credentials tab surfaces detected credential count badge and kept-secret guidance without leaving stale state.
    const tabByLabel = (label: string) =>
      Array.from(container.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(t => t.textContent?.includes(label))!
    const credentialsTab = tabByLabel('Credentials')
    expect(credentialsTab.textContent).toContain('1')
    await act(async () => credentialsTab.click())
    expect(credentialsTab.getAttribute('aria-selected')).toBe('true')
    const credentialsPanel = document.getElementById(credentialsTab.getAttribute('aria-controls')!)
    expect(credentialsPanel).not.toBeNull()
    expect(credentialsPanel!.hidden).toBe(false)
    expect(credentialsPanel!.querySelector('[data-testid="device-capture-credentials"]')?.textContent).toContain('Device bearer token')

    // Click Data & parameters tab first and assert server pre_applied and manual_review_required correlation badges visibly.
    const dataTab = tabByLabel('Data & parameters')
    await act(async () => dataTab.click())
    expect(dataTab.getAttribute('aria-selected')).toBe('true')
    const dataPanel = document.getElementById(dataTab.getAttribute('aria-controls')!)
    expect(dataPanel).not.toBeNull()
    expect(dataPanel!.hidden).toBe(false)
    const dataText = dataPanel!.querySelector('.rec-correlations')?.textContent || ''
    expect(dataText).toContain('Auto-applied')
    expect(dataText).toContain('Manual review required')

    // Diagnostics tab surfaces preview warnings count and details.
    const diagnosticsTab = tabByLabel('Diagnostics')
    await act(async () => diagnosticsTab.click())
    expect(diagnosticsTab.getAttribute('aria-selected')).toBe('true')
    const diagnosticsPanel = document.getElementById(diagnosticsTab.getAttribute('aria-controls')!)
    expect(diagnosticsPanel).not.toBeNull()
    expect(diagnosticsPanel!.hidden).toBe(false)
    expect(diagnosticsPanel!.textContent).toContain('Check correlation before running')

    // Changing option when preview already exists marks conversion stale inside the header (outside [hidden] panels) even when Diagnostics tab is active.
    await act(async () => {
      paramCheckbox.click()
    })
    const staleNotice = container.querySelector<HTMLElement>('[data-testid="device-capture-stale"]')
    expect(staleNotice).not.toBeNull()
    expect(staleNotice!.closest('[hidden]')).toBeNull()
    expect(staleNotice!.textContent).toContain('Conversion options changed. Run Convert to script again before saving.')
    expect(button('Convert to script').className).toContain('btn-primary')
    expect(button('Save to script library').disabled).toBe(true)
    await act(async () => button('Convert to script').click())
    expect(agent.previewConversion).toHaveBeenNthCalledWith(2, 'cap-1', {
      name: 'iPad',
      parameterize: false,
      http_version_mode: 'exact',
    })
  })

  it('keeps the review workspace and Save to script library retry available if capture becomes null after an uncertain save', async () => {
    const commit = vi.fn().mockRejectedValueOnce(new Error('network timeout'))
    const onImported = vi.fn()
    await prepare(commit, onImported)

    await act(async () => button('Save to script library').click())
    expect(button('Save to script library').disabled).toBe(false)
    const originalPayload = JSON.parse(JSON.stringify(commit.mock.calls[0][0]))

    agent.getState.mockResolvedValue({ interfaces: [{ name: 'en0', address: '192.168.1.20' }], capture: null })
    await act(async () => root.render(
      <DeviceCapturePanel
        connection={{ ...connection, session_id: 'repaired', token: 'new-token' }}
        projectId="p1"
        folderId="f1"
        commitGenericImportBatch={commit}
        onImported={onImported}
      />,
    ))

    expect(container.querySelector('.rec-review-workspace')).not.toBeNull()
    expect(container.querySelector('[data-testid="device-capture-review"]')).not.toBeNull()
    expect(container.querySelector('[aria-label="Device capture conversion options"]')).toBeNull()
    expect(button('Convert to script').disabled).toBe(true)
    expect(button('Export HAR').disabled).toBe(true)
    expect(button('Save to script library').disabled).toBe(false)

    commit.mockResolvedValueOnce({ scripts: [{ id: 's-retried', name: 'iPad' }], count: 1 })
    await act(async () => button('Save to script library').click())

    expect(commit).toHaveBeenCalledTimes(2)
    expect(commit.mock.calls[1][0]).toEqual(originalPayload)
    expect(agent.attest).toHaveBeenCalledTimes(1)
    expect(button('Saved').disabled).toBe(true)
    expect(onImported).toHaveBeenCalledWith({ scripts: [{ id: 's-retried', name: 'iPad' }] })
  })
})
