import { useEffect, useState } from 'react'

import { getDesktopBridge } from '../desktop/desktopBridge'
import { saveBlobViaBridge } from '../desktop/desktopFiles'
import { getWailsEventRuntime } from '../desktop/wailsRuntime'
import { copyTextToClipboard } from '../utils/clipboardUtils'

import './AuthGate.css'

// A local database this version refused (desktop/database_refusal.go).
// stuck_files: files an earlier Start fresh left under their new names, each
// with the name to move it back to; marker_path records them.
// kind: '' move it back; 'extra_name' the same file also has its original
// name (remove the new one); 'conflict' a different file has the original name.
type StuckFile = { current: string; original: string; kind?: string }
type StartupRefusal = {
  cause: string; reason?: string; message: string; detail: string; remedy?: string; can_start_fresh: boolean; database_path: string
  stuck_files?: StuckFile[]; marker_path?: string
}
// start_error: the files moved, but the local engine then did not start.
type StartFreshResult = { moved_to: string[]; database_path: string; start_error?: string; warning?: string }
type StartFreshState = { pending: boolean; result?: StartFreshResult; error?: string }

function parseJSON<T>(text: string | undefined): T | undefined {
  if (!text) return undefined
  try {
    return JSON.parse(text) as T
  } catch {
    return undefined
  }
}

export default function DesktopStartupFailure({ message }: { message: string }) {
  const bridge = getDesktopBridge()
  const runtime = getWailsEventRuntime()
  const [refusal, setRefusal] = useState<StartupRefusal>()
  const [startFresh, setStartFresh] = useState<StartFreshState>({ pending: false })
  useEffect(() => {
    let current = true
    bridge?.GetStartupRefusal?.().then(text => {
      if (current) setRefusal(parseJSON<StartupRefusal>(text))
    }, () => undefined)
    return () => { current = false }
  }, [bridge])
  // Only this click moves the refused database aside: the old files are
  // renamed (never overwritten or deleted) and the engine starts on a new,
  // empty database. The screen then says where the old files went.
  const runStartFresh = async () => {
    if (!bridge?.StartFresh || startFresh.pending) return
    setStartFresh({ pending: true })
    try {
      const result = parseJSON<StartFreshResult>(await bridge.StartFresh())
      setStartFresh({ pending: false, result: result ?? { moved_to: [], database_path: '' } })
    } catch (cause: unknown) {
      setStartFresh({ pending: false, error: cause instanceof Error ? cause.message : String(cause) })
      // A move whose undo failed turns Start fresh off (some files are
      // under their new names): show the refusal as it is now, without
      // the button.
      const current = parseJSON<StartupRefusal>(await bridge.GetStartupRefusal?.().catch(() => undefined))
      if (current) setRefusal(current)
    }
  }
  const [diagnostics, setDiagnostics] = useState<{ pending: boolean; message: string; failed: boolean }>({ pending: false, message: '', failed: false })
  // The engine cannot be restarted from inside this window, so the next best
  // help is a diagnostics file the user can attach to a support request. The
  // bridge returns the bundle's JSON; it is saved where the person chooses, or
  // copied when the shell cannot show a Save dialog.
  const exportDiagnostics = async () => {
    if (!bridge?.ExportDiagnostics || diagnostics.pending) return
    setDiagnostics({ pending: true, message: '', failed: false })
    try {
      const bundle = await bridge.ExportDiagnostics()
      const outcome = await saveBlobViaBridge(new Blob([bundle], { type: 'application/json' }), 'apexload-diagnostics.json')
      if (outcome === 'saved') setDiagnostics({ pending: false, message: 'Diagnostics saved.', failed: false })
      else if (outcome === 'cancelled') setDiagnostics({ pending: false, message: 'Diagnostics export cancelled.', failed: false })
      else if (await copyTextToClipboard(bundle)) setDiagnostics({ pending: false, message: 'Diagnostics copied to the clipboard.', failed: false })
      else setDiagnostics({ pending: false, message: 'Diagnostics could not be saved or copied.', failed: true })
    } catch (cause: unknown) {
      setDiagnostics({ pending: false, message: `Diagnostics could not be exported: ${cause instanceof Error ? cause.message : String(cause)}`, failed: true })
    }
  }
  if (startFresh.result) {
    const [movedDatabase, ...movedSidecars] = startFresh.result.moved_to
    const startError = startFresh.result.start_error
    if (startError) {
      // The old files moved, so there is nothing left to Start fresh from:
      // say where they went and why the engine did not start.
      return (
        <div className="auth-gate-shell">
          <section className="auth-gate-card auth-gate-card--error" role="alert">
            <p className="auth-gate-kicker">APEX Load Desktop</p>
            <h1>Local engine failed to start</h1>
            {movedDatabase && <p>The old database was kept and moved to <code>{movedDatabase}</code>.</p>}
            {movedSidecars.length > 0 && (
              <p className="auth-gate-note">Its journal files moved with it: {movedSidecars.map(path => <code key={path}>{path} </code>)}</p>
            )}
            <p>The local engine did not start on the new, empty database: {startError}</p>
            {startFresh.result.warning && <p className="auth-gate-error">{startFresh.result.warning}</p>}
            <p className="auth-gate-note">Quit and reopen APEX Load to retry. If it fails again, export diagnostics and include them when you report the problem.</p>
            <div className="auth-gate-actions">
              {runtime?.Quit && (
                <button className="auth-gate-action" type="button" onClick={() => runtime.Quit?.()}>Quit APEX Load</button>
              )}
              {bridge?.ExportDiagnostics && (
                <button className="auth-gate-action" type="button" onClick={() => { void exportDiagnostics() }} disabled={diagnostics.pending}>{diagnostics.pending ? 'Exporting diagnostics…' : 'Export diagnostics…'}</button>
              )}
            </div>
            {diagnostics.message && <p className={diagnostics.failed ? 'auth-gate-error' : 'auth-gate-note'} role="status">{diagnostics.message}</p>}
          </section>
        </div>
      )
    }
    return (
      <div className="auth-gate-shell">
        <section className="auth-gate-card" role="status">
          <p className="auth-gate-kicker">APEX Load Desktop</p>
          <h1>Started with a new database</h1>
          {movedDatabase && <p>The old database was kept and moved to <code>{movedDatabase}</code>.</p>}
          {movedSidecars.length > 0 && (
            <p className="auth-gate-note">Its journal files moved with it: {movedSidecars.map(path => <code key={path}>{path} </code>)}</p>
          )}
          {startFresh.result.database_path && (
            <p className="auth-gate-note">APEX Load now uses a new, empty database at <code>{startFresh.result.database_path}</code>.</p>
          )}
          {startFresh.result.warning && <p className="auth-gate-error" role="status">{startFresh.result.warning}</p>}
          <div className="auth-gate-actions">
            <button className="auth-gate-action" type="button" onClick={() => window.location.reload()}>Continue</button>
          </div>
        </section>
      </div>
    )
  }
  return (
    <div className="auth-gate-shell">
      <section className="auth-gate-card auth-gate-card--error" role="alert">
        <p className="auth-gate-kicker">APEX Load Desktop</p>
        <h1>{refusal ? 'Local database cannot be used' : 'Local engine failed to start'}</h1>
        <p>{refusal?.message || message || 'The embedded controller did not report a usable loopback address.'}</p>
        {refusal?.stuck_files && refusal.stuck_files.length > 0 && (
          <ul className="auth-gate-note" aria-label="Files to move back">
            {refusal.stuck_files.map(file => (
              <li key={file.current}>{file.kind === 'extra_name'
                ? <>Remove the extra name <code>{file.current}</code> (the same file as <code>{file.original}</code>)</>
                : file.kind === 'conflict'
                  ? <><code>{file.current}</code>: a different file now has the name <code>{file.original}</code>; compare them before moving anything, then move or delete <code>{file.current}</code>, or rename <code>{file.original}</code> aside and move <code>{file.current}</code> back to <code>{file.original}</code>. The block ends once that name is gone.</>
                  : <>Move <code>{file.current}</code> back to <code>{file.original}</code></>}</li>
            ))}
          </ul>
        )}
        {refusal?.marker_path && <p className="auth-gate-note">Recorded in <code>{refusal.marker_path}</code>.</p>}
        {refusal?.detail && (
          <details className="auth-gate-note">
            <summary>Details</summary>
            <p>{refusal.detail}</p>
            {refusal.database_path && <p>Database file: <code>{refusal.database_path}</code></p>}
          </details>
        )}
        {!refusal && (
          <p className="auth-gate-note">Quit and reopen APEX Load to retry the local engine. If it fails again, export diagnostics and include them when you report the problem.</p>
        )}
        <div className="auth-gate-actions">
          {refusal?.can_start_fresh && bridge?.StartFresh && (
            <button className="auth-gate-action" type="button" onClick={() => { void runStartFresh() }} disabled={startFresh.pending}>
              {startFresh.pending ? 'Starting fresh…' : 'Start fresh'}
            </button>
          )}
          {runtime?.Quit && (
            <button className="auth-gate-action" type="button" onClick={() => runtime.Quit?.()}>Quit APEX Load</button>
          )}
          {bridge?.ExportDiagnostics && (
            <button className="auth-gate-action" type="button" onClick={() => { void exportDiagnostics() }} disabled={diagnostics.pending}>{diagnostics.pending ? 'Exporting diagnostics…' : 'Export diagnostics…'}</button>
          )}
          {bridge?.OpenLogsFolder && (
            <button className="auth-gate-action" type="button" onClick={() => { void bridge.OpenLogsFolder?.().catch(() => undefined) }}>Open logs</button>
          )}
          {bridge?.OpenAppDataFolder && (
            <button className="auth-gate-action" type="button" onClick={() => { void bridge.OpenAppDataFolder?.().catch(() => undefined) }}>Open app data</button>
          )}
        </div>
        {startFresh.error && <p className="auth-gate-error" role="status">Start fresh failed: {startFresh.error}</p>}
        {diagnostics.message && <p className={diagnostics.failed ? 'auth-gate-error' : 'auth-gate-note'} role="status">{diagnostics.message}</p>}
      </section>
    </div>
  )
}
