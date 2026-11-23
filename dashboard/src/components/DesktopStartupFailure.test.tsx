// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { WailsDesktopBridge } from '../desktop/desktopBridge'
import type { WailsEventRuntime } from '../desktop/wailsRuntime'
import DesktopStartupFailure from './DesktopStartupFailure'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
type BridgeWindow = typeof window & { go?: { main?: { App?: WailsDesktopBridge } } }
type RuntimeWindow = typeof window & { runtime?: WailsEventRuntime }

describe('DesktopStartupFailure', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
    delete (window as BridgeWindow).go
    delete (window as RuntimeWindow).runtime
    Reflect.deleteProperty(navigator, 'clipboard')
    vi.restoreAllMocks()
  })

  it('shows the native startup detail and API-independent recovery actions', async () => {
    const openLogs = vi.fn().mockResolvedValue(undefined)
    const openData = vi.fn().mockResolvedValue(undefined)
    const quit = vi.fn()
    ;(window as BridgeWindow).go = { main: { App: { OpenLogsFolder: openLogs, OpenAppDataFolder: openData } } }
    ;(window as RuntimeWindow).runtime = { Quit: quit }
    await act(async () => root.render(<DesktopStartupFailure message="bind: address already in use" />))

    expect(container.querySelector('[role="alert"]')).toBeTruthy()
    expect(container.textContent).toContain('Local engine failed to start')
    expect(container.textContent).toContain('bind: address already in use')
    expect(container.textContent).toContain('Quit and reopen APEX Load to retry the local engine.')
    expect(container.textContent).not.toContain('Retry startup')
    const buttons = Array.from(container.querySelectorAll('button'))
    await act(async () => buttons.find(button => button.textContent === 'Quit APEX Load')?.click())
    await act(async () => buttons.find(button => button.textContent === 'Open logs')?.click())
    await act(async () => buttons.find(button => button.textContent === 'Open app data')?.click())
    expect(quit).toHaveBeenCalledTimes(1)
    expect(openLogs).toHaveBeenCalledTimes(1)
    expect(openData).toHaveBeenCalledTimes(1)
  })

  // The bridge returns the bundle's JSON: it is saved where the person
  // chooses, or copied when the shell has no Save dialog.
  it('saves the diagnostics bundle where the person chooses', async () => {
    const bundle = '{"product":"APEX Load Desktop"}'
    const exportDiagnostics = vi.fn().mockResolvedValue(bundle)
    const saveDialog = vi.fn().mockResolvedValue('/Users/me/apexload-diagnostics.json')
    const write = vi.fn().mockResolvedValue(undefined)
    ;(window as BridgeWindow).go = { main: { App: { ExportDiagnostics: exportDiagnostics, SaveFileDialogNative: saveDialog, WriteFileBase64: write } } }
    await act(async () => root.render(<DesktopStartupFailure message="bind: address already in use" />))
    const button = Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Export diagnostics…')
    await act(async () => button?.click())
    expect(saveDialog).toHaveBeenCalledWith('Save', 'apexload-diagnostics.json', expect.any(String))
    expect(atob(write.mock.calls[0][1] as string)).toBe(bundle)
    expect(container.textContent).toContain('Diagnostics saved.')
    expect(container.textContent).not.toContain('product')
  })

  const preBaselineRefusal = JSON.stringify({
    cause: 'pre_baseline',
    message: 'Your local database predates the new APEX Load database schema.',
    detail: 'this SQLite database was created before the new schema',
    can_start_fresh: true,
    database_path: '/Users/me/Library/Application Support/APEX Load/apexload.db',
  })

  // Nothing is moved until the person chooses Start fresh; then the screen
  // says where the old files went.
  it('offers Start fresh for a refused database and shows where the old file went', async () => {
    const startFresh = vi.fn().mockResolvedValue(JSON.stringify({
      moved_to: ['/data/apexload.pre-baseline-20261122T230405Z.db', '/data/apexload.pre-baseline-20261122T230405Z.db-wal'],
      database_path: '/data/apexload.db',
    }))
    const reload = vi.fn()
    vi.spyOn(window, 'location', 'get').mockReturnValue({ ...window.location, reload })
    ;(window as BridgeWindow).go = { main: { App: { GetStartupRefusal: vi.fn().mockResolvedValue(preBaselineRefusal), StartFresh: startFresh } } }
    await act(async () => root.render(<DesktopStartupFailure message="raw refusal text" />))

    expect(container.textContent).toContain('Local database cannot be used')
    expect(container.textContent).toContain('predates the new APEX Load database schema')
    expect(container.textContent).not.toContain('Quit and reopen APEX Load to retry')
    expect(startFresh).not.toHaveBeenCalled()
    const button = Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Start fresh')
    expect(button).toBeTruthy()
    await act(async () => button?.click())
    expect(startFresh).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('Started with a new database')
    expect(container.textContent).toContain('moved to /data/apexload.pre-baseline-20261122T230405Z.db')
    expect(container.textContent).toContain('/data/apexload.pre-baseline-20261122T230405Z.db-wal')
    expect(container.textContent).toContain('new, empty database at /data/apexload.db')
    await act(async () => Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Continue')?.click())
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('reports a failed Start fresh and keeps the refusal on screen', async () => {
    const startFresh = vi.fn().mockRejectedValue(new Error('the old database was left in place: permission denied'))
    ;(window as BridgeWindow).go = { main: { App: { GetStartupRefusal: vi.fn().mockResolvedValue(preBaselineRefusal), StartFresh: startFresh } } }
    await act(async () => root.render(<DesktopStartupFailure message="raw refusal text" />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Start fresh')?.click())
    expect(container.textContent).toContain('Start fresh failed: the old database was left in place: permission denied')
    expect(container.textContent).toContain('Local database cannot be used')
  })

  // A move whose undo failed turns Start fresh off: the screen reloads the
  // refusal, hides the button and keeps the error naming the files to move
  // back.
  it('hides Start fresh after a partly undone move and keeps the move-back text', async () => {
    const partly = JSON.stringify({ ...JSON.parse(preBaselineRefusal), can_start_fresh: false, message: 'Start fresh could not finish and is off.' })
    const getRefusal = vi.fn().mockResolvedValueOnce(preBaselineRefusal).mockResolvedValue(partly)
    const startFresh = vi.fn().mockRejectedValue(new Error('the old database was only partly moved aside: … Move them back yourself before starting again'))
    ;(window as BridgeWindow).go = { main: { App: { GetStartupRefusal: getRefusal, StartFresh: startFresh } } }
    await act(async () => root.render(<DesktopStartupFailure message="raw refusal text" />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Start fresh')?.click())
    expect(container.textContent).toContain('Move them back yourself')
    expect(container.textContent).toContain('Start fresh could not finish and is off.')
    expect(Array.from(container.querySelectorAll('button')).some(candidate => candidate.textContent === 'Start fresh')).toBe(false)
  })

  it('lists each file to move back, and the record, without Start fresh', async () => {
    const stuck = JSON.stringify({
      cause: 'start_fresh_incomplete', message: 'An earlier Start fresh could not move every file back. Move each file listed below back to the name shown, then quit and reopen APEX Load.',
      detail: 'd', can_start_fresh: false, database_path: '/data/apexload.db', marker_path: '/data/.apexload-start-fresh-439ad753df9942d1.json',
      stuck_files: [{ current: '/data/apexload.pre-baseline-20260101T000000Z.db-wal', original: '/data/apexload.db-wal' }],
    })
    ;(window as BridgeWindow).go = { main: { App: { GetStartupRefusal: vi.fn().mockResolvedValue(stuck), StartFresh: vi.fn() } } }
    await act(async () => root.render(<DesktopStartupFailure message="raw" />))
    const items = Array.from(container.querySelectorAll('ul[aria-label="Files to move back"] li'))
    expect(items).toHaveLength(1)
    expect(Array.from(items[0].querySelectorAll('code')).map(code => code.textContent)).toEqual(['/data/apexload.pre-baseline-20260101T000000Z.db-wal', '/data/apexload.db-wal'])
    expect(container.textContent).toContain('quit and reopen APEX Load')
    expect(container.textContent).toContain('/data/.apexload-start-fresh-439ad753df9942d1.json')
    expect(Array.from(container.querySelectorAll('button')).some(candidate => candidate.textContent === 'Start fresh')).toBe(false)
  })

  it('says what to do for each kind of stuck file, and shows a Start fresh warning', async () => {
    const stuck = JSON.stringify({
      cause: 'start_fresh_incomplete', message: 'm', detail: 'd', can_start_fresh: false, database_path: '/data/apexload.db',
      stuck_files: [
        { current: '/data/a.pre-baseline-1.db-wal', original: '/data/apexload.db-wal', kind: 'extra_name' },
        { current: '/data/a.pre-baseline-1.db-shm', original: '/data/apexload.db-shm', kind: 'conflict' },
      ],
    })
    ;(window as BridgeWindow).go = { main: { App: { GetStartupRefusal: vi.fn().mockResolvedValue(stuck), StartFresh: vi.fn() } } }
    await act(async () => root.render(<DesktopStartupFailure message="raw" />))
    const items = Array.from(container.querySelectorAll('ul[aria-label="Files to move back"] li')).map(item => item.textContent)
    expect(items[0]).toContain('Remove the extra name')
    expect(items[1]).toContain('compare them before moving anything')
    expect(items[1]).toContain('The block ends once that name is gone')
    // The conflict's way back names both files: which one moves where.
    expect(items[1]).toContain('rename /data/apexload.db-shm aside and move /data/a.pre-baseline-1.db-shm back to /data/apexload.db-shm')
    expect(items[0]).not.toContain('back to')
  })

  it('shows the warning when the record of a finished Start fresh could not be removed', async () => {
    const startFresh = vi.fn().mockResolvedValue(JSON.stringify({ moved_to: ['/data/apexload.pre-baseline-1.db'], database_path: '/data/apexload.db', warning: 'The record of this Start fresh could not be removed.' }))
    ;(window as BridgeWindow).go = { main: { App: { GetStartupRefusal: vi.fn().mockResolvedValue(preBaselineRefusal), StartFresh: startFresh } } }
    await act(async () => root.render(<DesktopStartupFailure message="raw" />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Start fresh')?.click())
    expect(container.textContent).toContain('The record of this Start fresh could not be removed.')
  })

  it('shows the record warning when the engine also failed to start', async () => {
    const startFresh = vi.fn().mockResolvedValue(JSON.stringify({ moved_to: ['/data/apexload.pre-baseline-1.db'], database_path: '/data/apexload.db', start_error: 'boom', warning: 'The record of this Start fresh could not be removed.' }))
    ;(window as BridgeWindow).go = { main: { App: { GetStartupRefusal: vi.fn().mockResolvedValue(preBaselineRefusal), StartFresh: startFresh } } }
    await act(async () => root.render(<DesktopStartupFailure message="raw" />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Start fresh')?.click())
    expect(container.textContent).toContain('boom')
    expect(container.textContent).toContain('The record of this Start fresh could not be removed.')
  })

  // The files moved but the engine did not start: the screen says where the
  // old files went and why, and no longer offers Start fresh (nothing is
  // left to move).
  it('shows the moved files and the start error, without Start fresh, when the engine fails after the move', async () => {
    const startFresh = vi.fn().mockResolvedValue(JSON.stringify({
      moved_to: ['/data/apexload.pre-baseline-20261122T230405Z.db'],
      database_path: '/data/apexload.db',
      start_error: 'failed to initialize local storage: boom',
    }))
    ;(window as BridgeWindow).go = { main: { App: { GetStartupRefusal: vi.fn().mockResolvedValue(preBaselineRefusal), StartFresh: startFresh } } }
    await act(async () => root.render(<DesktopStartupFailure message="raw refusal text" />))
    await act(async () => Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Start fresh')?.click())
    expect(container.textContent).toContain('moved to /data/apexload.pre-baseline-20261122T230405Z.db')
    expect(container.textContent).toContain('did not start on the new, empty database: failed to initialize local storage: boom')
    expect(container.textContent).not.toContain('Local database cannot be used')
    const labels = Array.from(container.querySelectorAll('button')).map(candidate => candidate.textContent)
    expect(labels).not.toContain('Start fresh')
    expect(labels).not.toContain('Continue')
  })

  it('does not offer Start fresh for a database a newer version created', async () => {
    const refusal = JSON.stringify({ cause: 'newer_build', message: 'Your local database was created by a newer version of APEX Load.', detail: 'newer', can_start_fresh: false, database_path: '/data/apexload.db' })
    ;(window as BridgeWindow).go = { main: { App: { GetStartupRefusal: vi.fn().mockResolvedValue(refusal), StartFresh: vi.fn() } } }
    await act(async () => root.render(<DesktopStartupFailure message="raw refusal text" />))
    expect(container.textContent).toContain('created by a newer version of APEX Load')
    expect(Array.from(container.querySelectorAll('button')).some(candidate => candidate.textContent === 'Start fresh')).toBe(false)
  })

  it('keeps the generic failure screen when startup failed for another reason', async () => {
    ;(window as BridgeWindow).go = { main: { App: { GetStartupRefusal: vi.fn().mockResolvedValue(''), StartFresh: vi.fn() } } }
    await act(async () => root.render(<DesktopStartupFailure message="bind: address already in use" />))
    expect(container.textContent).toContain('Local engine failed to start')
    expect(container.textContent).toContain('bind: address already in use')
    expect(Array.from(container.querySelectorAll('button')).some(candidate => candidate.textContent === 'Start fresh')).toBe(false)
  })

  it('copies the diagnostics bundle when no Save dialog is available', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    ;(window as BridgeWindow).go = { main: { App: { ExportDiagnostics: vi.fn().mockResolvedValue('{"os":"darwin"}') } } }
    await act(async () => root.render(<DesktopStartupFailure message="bind: address already in use" />))
    const button = Array.from(container.querySelectorAll('button')).find(candidate => candidate.textContent === 'Export diagnostics…')
    await act(async () => button?.click())
    expect(writeText).toHaveBeenCalledWith('{"os":"darwin"}')
    expect(container.textContent).toContain('Diagnostics copied to the clipboard.')
  })
})
