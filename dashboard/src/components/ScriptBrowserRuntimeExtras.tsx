import { runtimeConfigFieldDisplayLabel } from '../types/generated/runtimeConfigCatalog'
import type { BrowserConfig, BrowserGeolocation } from '../types/scripts'
import { formatMillisecondsAsSecondsValue } from './runtimeTiming'

// The Author view's Playwright tab rows beyond identity, transport and
// evidence capture: the emulated geolocation (Target & identity), trace
// context and browser diagnostics (Errors, logging & diagnostics), and a
// read-only summary of the observer session (Security, proxy & auth).

type BrowserSettings = BrowserConfig | undefined
type OnBrowserChange = (browser: BrowserConfig) => void

const GEOLOCATION_FIELDS = [
  { key: 'latitude', min: -90, max: 90, placeholder: '37.7749' },
  { key: 'longitude', min: -180, max: 180, placeholder: '-122.4194' },
  { key: 'accuracy', min: 0, max: undefined, placeholder: 'Browser default' },
] as const satisfies ReadonlyArray<{ key: keyof BrowserGeolocation; min: number; max: number | undefined; placeholder: string }>

/** Latitude, longitude and accuracy of the emulated position; an emptied field is unset. */
export function BrowserGeolocationFields({ browser, onChange }: { browser: BrowserSettings; onChange: OnBrowserChange }) {
  const geolocation = browser?.geolocation
  const patch = (key: keyof BrowserGeolocation, value: number | undefined) => {
    const next: BrowserGeolocation = { ...geolocation }
    if (value === undefined) delete next[key]
    else next[key] = value
    const nextBrowser: BrowserConfig = { ...browser }
    if (Object.keys(next).length > 0) nextBrowser.geolocation = next
    else delete nextBrowser.geolocation
    onChange(nextBrowser)
  }
  return (
    <>
      {GEOLOCATION_FIELDS.map(spec => {
        const path = `config.browser.geolocation.${spec.key}`
        const label = runtimeConfigFieldDisplayLabel(path)
        return (
          <label key={spec.key} data-catalog-path={path}>
            <span>{label}</span>
            <input
              type="number"
              step="any"
              min={spec.min}
              max={spec.max}
              aria-label={label}
              placeholder={spec.placeholder}
              value={geolocation?.[spec.key] ?? ''}
              onChange={e => {
                const raw = e.target.value.trim()
                if (raw === '') {
                  patch(spec.key, undefined)
                  return
                }
                const parsed = Number(raw)
                if (!Number.isFinite(parsed)) return
                patch(spec.key, Math.max(spec.min, spec.max === undefined ? parsed : Math.min(spec.max, parsed)))
              }}
            />
          </label>
        )
      })}
    </>
  )
}

function TriStateBrowserSelect({ path, value, onChange }: { path: 'config.browser.traceparent' | 'config.browser.ept_calibration'; value: boolean | undefined; onChange: (next: boolean | undefined) => void }) {
  const label = runtimeConfigFieldDisplayLabel(path)
  return (
    <label data-catalog-path={path}>
      <span>{label}</span>
      <select aria-label={label} value={value === undefined ? '' : String(value)} onChange={e => onChange(e.target.value === '' ? undefined : e.target.value === 'true')}>
        <option value="">Default (off)</option>
        <option value="true">Enabled</option>
        <option value="false">Disabled</option>
      </select>
    </label>
  )
}

/** Browser traceparent injection, Salesforce EPT calibration and the experience canary. */
export function BrowserDiagnosticsFields({ browser, onChange }: { browser: BrowserSettings; onChange: OnBrowserChange }) {
  const setOptional = (key: 'traceparent' | 'ept_calibration', value: boolean | undefined) => {
    const next: BrowserConfig = { ...browser }
    if (value === undefined) delete next[key]
    else next[key] = value
    onChange(next)
  }
  return (
    <>
      <TriStateBrowserSelect path="config.browser.traceparent" value={browser?.traceparent} onChange={value => setOptional('traceparent', value)} />
      <TriStateBrowserSelect path="config.browser.ept_calibration" value={browser?.ept_calibration} onChange={value => setOptional('ept_calibration', value)} />
      <label data-catalog-path="config.browser.experience_canary" className="checkbox-label">
        <input type="checkbox" checked={browser?.experience_canary ?? false}
          onChange={e => onChange({ ...browser, experience_canary: e.target.checked })} />
        <span>{runtimeConfigFieldDisplayLabel('config.browser.experience_canary')}</span>
      </label>
    </>
  )
}

const SESSION_STRATEGY_LABELS: Record<string, string> = {
  storage_state_pool: 'Storage state pool',
  salesforce_jwt: 'Salesforce JWT',
  login_steps: 'Login steps',
}

/**
 * What the observer session sets, read-only: the identities hold secret
 * references, so the session is edited in the script source.
 */
export function BrowserSessionSummary({ browser }: { browser: BrowserSettings }) {
  const session = browser?.session
  if (!session || Object.keys(session).length === 0) return null
  const identities = session.identities?.length ?? 0
  const rows: Array<[string, string]> = [
    [runtimeConfigFieldDisplayLabel('config.browser.session.strategy') ?? 'Strategy', session.strategy ? SESSION_STRATEGY_LABELS[session.strategy] ?? session.strategy : 'Not set'],
    [runtimeConfigFieldDisplayLabel('config.browser.session.identities') ?? 'Identities', identities === 0 ? 'None' : `${identities} ${identities === 1 ? 'identity' : 'identities'}`],
  ]
  if (session.preflight_url) rows.push([runtimeConfigFieldDisplayLabel('config.browser.session.preflight_url') ?? 'Preflight URL', session.preflight_url])
  if (session.start_gap_ms !== undefined) rows.push([runtimeConfigFieldDisplayLabel('config.browser.session.start_gap_ms') ?? 'Start gap', `${session.start_gap_ms} ms (${formatMillisecondsAsSecondsValue(session.start_gap_ms)} s)`])
  if (session.jwt?.login_url) rows.push([runtimeConfigFieldDisplayLabel('config.browser.session.jwt.login_url') ?? 'JWT login URL', session.jwt.login_url])
  return (
    <div className="full-width" data-testid="browser-session-summary">
      <h5>Observer session</h5>
      <dl className="runtime-readonly-list">
        {rows.map(([term, value]) => (
          <div key={term}>
            <dt>{term}</dt>
            <dd>{value}</dd>
          </div>
        ))}
      </dl>
      <p className="form-hint">Read-only here; edit the observer session in the script source.</p>
    </div>
  )
}
