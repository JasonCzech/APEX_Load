import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'

import type {
  HTTPConfig,
  ScriptActionDefinition,
  ScriptHeaderEntry,
} from '../types/scripts'
import {
  formatHTTPSettingsSummary,
  parseBulkCookies,
  parseBulkHeaders,
} from './httpRequestDefaultsModel'
import { httpSequenceRequests } from './scriptActionHelpers'
import { isRecordedStateHeader } from './credentialPreviewPolicy'
import { ClearableTextOverrideInput } from './runtime-settings/ScenarioOverrideFields'
import { inheritedPlaceholder } from './runtimeFieldParsers'
import type { RuntimeOverrideFieldRenderer } from './runtimeTabs/runtimeOverrideTabContext'
import { useRuntimeCompanionRail } from './runtime-settings/RuntimeCompanionRailContext'
import { TriStateField } from './RuntimeConfigFieldControls'

export type HTTPRuntimeActionType = 'cookie_clear' | 'cache_clear' | 'http_connections_close'

interface HttpRequestDefaultsEditorProps {
  actions?: ScriptActionDefinition[]
  newUserEachIteration?: boolean
  onAddRuntimeAction?: (type: HTTPRuntimeActionType) => void
  onChange: (patch: Partial<HTTPConfig>) => void
  onNewUserEachIterationChange?: (enabled: boolean) => void
  originLabel?: string
  /**
   * Hide the two-state cookie jar, clear-cookies, HTTP cache, new-user and
   * trace context controls. The scenario/group override editor sets it and
   * renders its own three-state (Inherit / Enabled / Disabled) controls for
   * those paths.
   */
  hideBooleanPolicyControls?: boolean
  section: 'request' | 'session'
  value: HTTPConfig
  /**
   * Where the default header rows come from, for the effective request
   * preview (defaults to originLabel).
   */
  headerOriginLabel?: string
  /**
   * An override layer (the scenario editor): each control carries its
   * provenance badge and reset action, and the typed request inputs show this
   * layer's own value with the inherited one as the placeholder, so emptying
   * one inherits again.
   */
  overrideLayer?: HttpRequestDefaultsOverrideLayer
}

export interface HttpRequestDefaultsOverrideLayer {
  renderField: RuntimeOverrideFieldRenderer
  /** This layer's string override ("" for an override with no value), or undefined while it inherits. */
  stringOverride: (path: string) => string | undefined
  /** The HTTP settings the layers below supply. */
  inherited: HTTPConfig
  resetPaths: (...paths: string[]) => void
}

/** The default header rows (cookies included) are one override unit: the ordered list and the compatibility map. */
const HEADER_UNIT_PATHS = ['http.default_header_list', 'http.default_headers'] as const
const TYPED_REQUEST_FIELDS: ReadonlyArray<{ key: 'user_agent' | 'accept_encoding' | 'accept_language'; label: string; placeholder: string; wide?: boolean }> = [
  { key: 'user_agent', label: 'User-Agent', placeholder: 'Mozilla/5.0 …', wide: true },
  { key: 'accept_encoding', label: 'Accept-Encoding', placeholder: 'gzip, deflate, br' },
  { key: 'accept_language', label: 'Accept-Language', placeholder: 'en-US,en;q=0.9' },
]

interface HeaderFinding {
  level: 'error' | 'warning'
  message: string
}

interface PinnedCookie {
  enabled: boolean
  name: string
  value: string
  /** The default-header entry this cookie was read from (absent for a new one). */
  entryIndex?: number
}

/** A pinned-cookie row's typed name and value, kept while the row is edited. */
interface CookieDraft {
  name: string
  value: string
}

interface PreviewHeader extends ScriptHeaderEntry {
  origin: string
}

interface SuppressedPreviewHeader extends PreviewHeader {
  suppressedBy: string
}

interface HeaderPreview {
  effective: PreviewHeader[]
  suppressed: SuppressedPreviewHeader[]
}

interface SocketCompatibilityPanelProps {
  additionalAttributes?: Record<string, string>
  originLabel?: string
}

const COMMON_HEADERS = [
  'Accept',
  'Accept-Charset',
  'Cache-Control',
  'Content-Type',
  'Cookie',
  'If-Match',
  'If-None-Match',
  'Origin',
  'Pragma',
  'Referer',
  'X-Correlation-ID',
  'X-Forwarded-For',
  'X-Request-ID',
  'X-Tenant-ID',
]

const TEMPLATE_OPTIONS = [
  { label: 'Parameter', value: '{{param.name}}' },
  { label: 'Data column', value: '{{data.source.column}}' },
  { label: 'Runtime variable', value: '{{var.name}}' },
  { label: 'Environment', value: '{{env.KEY}}' },
  { label: 'Secret', value: '{{secret.name}}' },
]

const TRANSPORT_OWNED_HEADERS = new Set([
  'content-length',
  'transfer-encoding',
  'trailer',
  'proxy-authorization',
])
const HOP_BY_HOP_HEADERS = new Set(['connection', 'keep-alive', 'proxy-connection', 'te', 'upgrade'])
const TYPED_HEADERS = new Set(['user-agent', 'accept-encoding', 'accept-language', 'authorization', 'traceparent'])
const SENSITIVE_HEADER_PATTERN = /(?:authorization|cookie|api[-_]?key|token|secret|password|credential)/i
const VALID_HEADER_NAME = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/

function enabled(entry: ScriptHeaderEntry): boolean {
  return entry.enabled !== false
}

function canonical(name: string): string {
  return name.trim().toLowerCase()
}

function defaultHeaderEntries(value: HTTPConfig): ScriptHeaderEntry[] {
  const ordered = (value.default_header_list || []).map(header => ({ ...header }))
  const orderedNames = new Set(ordered.map(header => canonical(header.name)).filter(Boolean))
  const compatibility = Object.entries(value.default_headers || {})
    .filter(([name]) => !orderedNames.has(canonical(name)))
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([name, headerValue]) => ({ name, value: headerValue }))
  return [...ordered, ...compatibility]
}

function cookiePairs(entries: ScriptHeaderEntry[]): PinnedCookie[] {
  return entries.flatMap((entry, entryIndex) => {
    if (canonical(entry.name) !== 'cookie') return []
    return entry.value.split(';').map(part => part.trim()).filter(Boolean).map(part => {
      const separator = part.indexOf('=')
      const name = separator >= 0 ? part.slice(0, separator).trim() : part
      const value = separator >= 0 ? part.slice(separator + 1).trim() : ''
      return {
        enabled: enabled(entry),
        name,
        value,
        entryIndex,
      }
    })
  })
}

function serializeCookie(cookie: PinnedCookie): string {
  return `${cookie.name.trim()}=${cookie.value}`
}

/**
 * Why a typed cookie name or value cannot be stored as written: the Cookie
 * header separates pairs with ";" and a name from its value with the first
 * "=", so those characters would split the row or move text into the value.
 */
function cookieTypingError(name: string, value: string): string {
  if (/[;=]/.test(name)) return 'A cookie name cannot contain "=" or ";".'
  if (value.includes(';')) return 'A cookie value cannot contain ";". Add another cookie instead.'
  return ''
}

function headerFindings(entry: ScriptHeaderEntry, all: ScriptHeaderEntry[], httpVersion: string): HeaderFinding[] {
  if (!enabled(entry)) return []
  const name = entry.name.trim()
  const normalized = canonical(name)
  const findings: HeaderFinding[] = []
  if (!name || !VALID_HEADER_NAME.test(name)) {
    findings.push({ level: 'error', message: 'Enter a valid HTTP header name.' })
    return findings
  }
  if (/[\r\n]/.test(entry.value)) {
    findings.push({ level: 'error', message: `${name} contains characters that are not valid on the HTTP wire.` })
  }
  if (TRANSPORT_OWNED_HEADERS.has(normalized)) {
    findings.push({ level: 'error', message: `${name} is owned by the HTTP transport and cannot be set manually.` })
  }
  if (HOP_BY_HOP_HEADERS.has(normalized) && httpVersion !== '1.1') {
    findings.push({ level: 'error', message: `${name} requires exact HTTP/1.1 mode.` })
  }
  if ((normalized === 'host' || normalized === 'user-agent') &&
    all.filter(candidate => enabled(candidate) && canonical(candidate.name) === normalized).length > 1) {
    findings.push({ level: 'error', message: `${name} can appear only once.` })
  }
  if (TYPED_HEADERS.has(normalized)) {
    findings.push({ level: 'warning', message: `${name} duplicates a typed HTTP setting; this row is authoritative.` })
  }
  if (sensitiveHeader(name) &&
    entry.value &&
    !entry.value.includes('{{secret.')) {
    findings.push({ level: 'warning', message: `${name} may contain a credential. Prefer a {{secret.*}} reference.` })
  }
  return findings
}

function cookieNameError(cookie: PinnedCookie, all: PinnedCookie[]): string {
  if (!cookie.enabled) return ''
  const name = cookie.name.trim()
  if (!name || !VALID_HEADER_NAME.test(name)) return 'Enter a valid cookie name.'
  if (all.filter(candidate => candidate.enabled && candidate.name.trim() === name).length > 1) {
    return 'Cookie names must be unique in the pinned-cookie editor.'
  }
  return ''
}

function socketOptionWasMapped(key: string, value: string): boolean {
  const option = key.trim().toLowerCase()
  if (/web_set_sockets_option\.(?:ssl_version|tls_version)$/.test(option)) {
    return /^(?:tls(?:\s*1\.[0-3]|1[0-3])|tls)$/i.test(value.trim())
  }
  if (/web_set_sockets_option\.(?:close_keepalive_connections|close_keep_alive_connections)$/.test(option)) {
    return /^(?:1|true|yes|on)$/i.test(value.trim())
  }
  if (/web_set_sockets_option\.(?:max_connections_per_host|max_connections)$/.test(option)) {
    return Number.isInteger(Number(value)) && Number(value) > 0
  }
  return false
}

export function SocketCompatibilityPanel({
  additionalAttributes,
  originLabel,
}: SocketCompatibilityPanelProps) {
  const options = Object.entries(additionalAttributes || {})
    .filter(([key]) => key.toLowerCase().startsWith('web_set_sockets_option'))
    .sort(([left], [right]) => left.localeCompare(right))
  if (options.length === 0) return null

  return (
    <section className="http-socket-compatibility" aria-labelledby="socket-compatibility-heading">
      <div className="http-settings-card-heading">
        <div>
          <h5 id="socket-compatibility-heading">Imported socket compatibility</h5>
          <p>Source options are preserved for traceability. Supported values are mapped to typed settings; review-only values are never passed through as operating-system socket strings.</p>
        </div>
        {originLabel && <span className="http-setting-origin">{originLabel}</span>}
      </div>
      <div className="http-socket-compatibility-list" role="list">
        {options.map(([key, value]) => {
          const mapped = socketOptionWasMapped(key, value)
          return (
            <div role="listitem" key={key}>
              <div><code>{key.replace(/^web_set_sockets_option\./i, '') || 'Unspecified option'}</code><span>{value || '(empty)'}</span></div>
              <strong className={mapped ? 'mapped' : 'review'}>{mapped ? 'Mapped to typed setting' : 'Review required'}</strong>
            </div>
          )
        })}
      </div>
    </section>
  )
}

function flattenActions(actions: ScriptActionDefinition[]): ScriptActionDefinition[] {
  return actions.flatMap(action => [
    action,
    ...flattenActions(httpSequenceRequests(action)),
    ...flattenActions(action.control?.steps || []),
    ...flattenActions(action.control?.else || []),
  ])
}

// Cookies and session, anti-forgery and tracing headers are state a
// recording or import carries, not credentials.
function sensitiveHeader(name: string): boolean {
  return SENSITIVE_HEADER_PATTERN.test(name) && !isRecordedStateHeader(name)
}

function previewHeaders(
  http: HTTPConfig,
  action?: ScriptActionDefinition,
  defaultOrigin = 'Script value',
): HeaderPreview {
  const typed: PreviewHeader[] = [
    ...(http.user_agent ? [{ name: 'User-Agent', value: http.user_agent, origin: 'Typed setting' }] : []),
    ...(http.accept_encoding ? [{ name: 'Accept-Encoding', value: http.accept_encoding, origin: 'Typed setting' }] : []),
    ...(http.accept_language ? [{ name: 'Accept-Language', value: http.accept_language, origin: 'Typed setting' }] : []),
    ...(http.auth?.type && http.auth.type !== 'none'
      ? [{ name: 'Authorization', value: '(generated from typed authentication)', origin: 'Typed authentication' }]
      : []),
    ...(http.traceparent === false
      ? []
      : [{ name: 'Traceparent', value: '(generated at runtime)', origin: 'Generated' }]),
  ]
  const defaultCandidates: PreviewHeader[] = defaultHeaderEntries(http)
    .map(header => ({ ...header, origin: defaultOrigin }))
  const defaultNames = new Set(defaultCandidates.map(header => canonical(header.name)))
  const validDefault = (header: PreviewHeader) =>
    enabled(header) &&
    !headerFindings(header, defaultCandidates, http.version || '')
      .some(finding => finding.level === 'error')
  const enabledDefaults = defaultCandidates.filter(validDefault)
  const defaultSuppressor = (name: string) => {
    const matching = defaultCandidates.filter(candidate => canonical(candidate.name) === canonical(name))
    if (matching.some(validDefault)) return defaultOrigin
    if (matching.some(enabled)) return 'Invalid default row'
    return 'Disabled default row'
  }
  const orderedNames = new Set((http.default_header_list || []).map(header => canonical(header.name)))
  const compatibilitySuppressed: SuppressedPreviewHeader[] = Object.entries(http.default_headers || {})
    .filter(([name]) => orderedNames.has(canonical(name)))
    .map(([name, value]) => ({
      name,
      value,
      origin: 'Compatibility default',
      suppressedBy: defaultSuppressor(name),
    }))
  const suppressedDefaults: SuppressedPreviewHeader[] = [
    ...typed
      .filter(header => defaultNames.has(canonical(header.name)))
      .map(header => ({
        ...header,
        suppressedBy: defaultSuppressor(header.name),
      })),
    ...compatibilitySuppressed,
  ]
  const inheritedDefaults: PreviewHeader[] = [
    ...typed.filter(header => !defaultNames.has(canonical(header.name))),
    ...enabledDefaults,
  ]
  if (!action) return { effective: inheritedDefaults, suppressed: suppressedDefaults }

  const actionList = action.header_list || []
  const validAction = (header: ScriptHeaderEntry) =>
    enabled(header) &&
    !headerFindings(header, actionList, http.version || '')
      .some(finding => finding.level === 'error')
  const enabledActionList = actionList.filter(validAction)
  const actionSuppressor = (name: string) => {
    const matching = actionList.filter(header => canonical(header.name) === canonical(name))
    if (matching.some(validAction)) return 'Action override'
    if (matching.some(enabled)) return 'Invalid action row'
    return 'Disabled action row'
  }
  const actionListNames = new Set(actionList.map(header => canonical(header.name)))
  const actionNames = new Set([
    ...Object.keys(action.headers || {}).map(canonical),
    ...actionList.map(header => canonical(header.name)),
  ])
  const inherited = inheritedDefaults.filter(header => !actionNames.has(canonical(header.name)))
  const actionMap: PreviewHeader[] = Object.entries(action.headers || {})
    .filter(([name]) => !actionListNames.has(canonical(name)))
    .map(([name, value]) => ({ name, value, origin: 'Action override' }))
  const actionOrdered: PreviewHeader[] = enabledActionList.map(header => ({
    ...header,
    origin: 'Action override',
  }))
  const suppressed: SuppressedPreviewHeader[] = [
    ...suppressedDefaults,
    ...inheritedDefaults
      .filter(header => actionNames.has(canonical(header.name)))
      .map(header => {
        const name = canonical(header.name)
        return {
          ...header,
          suppressedBy: actionListNames.has(name) ? actionSuppressor(name) : 'Action override',
        }
      }),
    ...Object.entries(action.headers || {})
      .filter(([name]) => actionListNames.has(canonical(name)))
      .map(([name, value]) => ({
        name,
        value,
        origin: 'Action compatibility map',
        suppressedBy: actionSuppressor(name) === 'Action override'
          ? 'Ordered action header'
          : actionSuppressor(name),
      })),
  ]
  return { effective: [...inherited, ...actionMap, ...actionOrdered], suppressed }
}

export default function HttpRequestDefaultsEditor({
  actions = [],
  newUserEachIteration = false,
  onAddRuntimeAction,
  onChange,
  onNewUserEachIterationChange,
  originLabel,
  hideBooleanPolicyControls = false,
  section,
  value,
  headerOriginLabel,
  overrideLayer,
}: HttpRequestDefaultsEditorProps) {
  const companionRail = useRuntimeCompanionRail()
  // On an override layer the header rows are one field: the badge and reset cover both paths.
  const headerUnitField = (label: string, control: ReactNode): ReactNode => (overrideLayer
    ? overrideLayer.renderField(HEADER_UNIT_PATHS[0], label, control, true, () => overrideLayer.resetPaths(...HEADER_UNIT_PATHS), [HEADER_UNIT_PATHS[1]])
    : control)
  const suggestionId = useId()
  const rootRef = useRef<HTMLDivElement>(null)
  const headerNameRefs = useRef<Array<HTMLInputElement | null>>([])
  const bulkTextareaRef = useRef<HTMLTextAreaElement>(null)
  const allEntries = useMemo(() => defaultHeaderEntries(value), [value])
  const headers = allEntries.filter(entry => canonical(entry.name) !== 'cookie')
  const cookies = cookiePairs(allEntries)
  const requestActions = useMemo(
    () => flattenActions(actions).filter(action => /^(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|request)$/i.test(action.type)),
    [actions],
  )
  const [previewActionIndex, setPreviewActionIndex] = useState(0)
  const [previewOpen, setPreviewOpen] = useState(false)
  const [bulkEditor, setBulkEditor] = useState<'cookies' | 'headers' | null>(null)
  const [bulkText, setBulkText] = useState('')
  const [bulkErrors, setBulkErrors] = useState<string[]>([])
  const firstInvalidHeaderIndex = headers.findIndex(entry =>
    headerFindings(entry, headers, value.version || '').some(finding => finding.level === 'error'))

  useEffect(() => {
    if (section !== 'request' || firstInvalidHeaderIndex < 0) return
    if (rootRef.current?.contains(document.activeElement)) return
    headerNameRefs.current[firstInvalidHeaderIndex]?.focus()
  }, [firstInvalidHeaderIndex, section])

  useEffect(() => {
    if (bulkEditor) bulkTextareaRef.current?.focus()
  }, [bulkEditor])

  useEffect(() => {
    setPreviewActionIndex(current =>
      Math.min(current, Math.max(0, requestActions.length - 1)))
  }, [requestActions.length])

  const commitEntries = (next: ScriptHeaderEntry[]) => {
    onChange({
      default_header_list: next.length ? next : undefined,
      default_headers: undefined,
    })
  }
  const replaceHeaderAt = (headerIndex: number, patch: Partial<ScriptHeaderEntry>) => {
    const source = headers[headerIndex]
    const sourceIndex = allEntries.indexOf(source)
    commitEntries(allEntries.map((entry, index) => index === sourceIndex ? { ...entry, ...patch } : entry))
  }
  const removeHeaderAt = (headerIndex: number) => {
    const source = headers[headerIndex]
    commitEntries(allEntries.filter(entry => entry !== source))
  }
  const moveHeader = (headerIndex: number, direction: -1 | 1) => {
    const targetHeaderIndex = headerIndex + direction
    if (targetHeaderIndex < 0 || targetHeaderIndex >= headers.length) return
    const next = [...allEntries]
    const sourceIndex = next.indexOf(headers[headerIndex])
    const targetIndex = next.indexOf(headers[targetHeaderIndex])
    ;[next[sourceIndex], next[targetIndex]] = [next[targetIndex], next[sourceIndex]]
    commitEntries(next)
  }
  // Each Cookie entry stays where it is among the other default headers. An
  // entry is rewritten only from its own cookies: an edit keeps a combined
  // "a=1; b=2" entry as one entry, unless its cookies no longer share one
  // enabled state; a new cookie is appended as an entry of its own.
  const commitCookies = (nextCookies: PinnedCookie[]) => {
    const byEntry = new Map<number, PinnedCookie[]>()
    const added: PinnedCookie[] = []
    for (const cookie of nextCookies) {
      if (cookie.entryIndex === undefined) added.push(cookie)
      else byEntry.set(cookie.entryIndex, [...(byEntry.get(cookie.entryIndex) ?? []), cookie])
    }
    const next = allEntries.flatMap((entry, index): ScriptHeaderEntry[] => {
      if (canonical(entry.name) !== 'cookie') return [entry]
      const own = byEntry.get(index) ?? []
      if (own.length === 0) return []
      const before = cookiePairs([entry])
      const unchanged = own.length === before.length && own.every((cookie, position) =>
        cookie.name === before[position].name && cookie.value === before[position].value && cookie.enabled === before[position].enabled)
      if (unchanged) return [{ ...entry, enabled: enabled(entry) }]
      if (own.every(cookie => cookie.enabled === own[0].enabled)) {
        return [{ ...entry, value: own.map(serializeCookie).join('; '), enabled: own[0].enabled }]
      }
      return own.map(cookie => ({ ...entry, value: serializeCookie(cookie), enabled: cookie.enabled }))
    })
    commitEntries([...next, ...added.map(cookie => ({ name: 'Cookie', value: serializeCookie(cookie), enabled: cookie.enabled }))])
  }
  // The row being typed into shows what was typed while it still stands for
  // the stored cookie (the stored text is trimmed, so a space typed at the end
  // survives) or while it cannot be stored (an inline error explains why).
  // Each row keeps its own draft, by row position.
  const [cookieDrafts, setCookieDrafts] = useState<ReadonlyMap<number, CookieDraft>>(() => new Map())
  const cookieRow = (cookie: PinnedCookie, index: number) => {
    const draft = cookieDrafts.get(index) ?? null
    const typingError = draft ? cookieTypingError(draft.name, draft.value) : ''
    const shown = draft && (typingError || (draft.name.trim() === cookie.name && draft.value.trim() === cookie.value))
      ? draft
      : { name: cookie.name, value: cookie.value }
    return { shown, typingError }
  }
  // Leaving a row drops a draft the stored cookie already shows; one that
  // cannot be stored stays, with its error, until it is corrected.
  const leaveCookie = (index: number) => setCookieDrafts(current => {
    const draft = current.get(index)
    if (!draft || cookieTypingError(draft.name, draft.value)) return current
    const next = new Map(current)
    next.delete(index)
    return next
  })
  const typeCookie = (index: number, typed: CookieDraft) => {
    setCookieDrafts(current => new Map(current).set(index, typed))
    if (cookieTypingError(typed.name, typed.value)) return
    commitCookies(cookies.map((item, itemIndex) => itemIndex === index ? { ...item, ...typed } : item))
  }
  // A removed row takes its draft with it; the rows after it move up one.
  const removeCookie = (index: number) => {
    setCookieDrafts(current => new Map([...current].flatMap(([row, draft]) => row === index ? [] : [[row > index ? row - 1 : row, draft] as const])))
    commitCookies(cookies.filter((_, itemIndex) => itemIndex !== index))
  }

  const selectedAction = requestActions[Math.min(previewActionIndex, Math.max(0, requestActions.length - 1))]
  const headerPreview = previewHeaders(value, selectedAction, headerOriginLabel || originLabel || 'Script value')
  const previewValidationErrors = [
    ...headers.flatMap(header => headerFindings(header, headers, value.version || '')),
    ...(selectedAction?.header_list || []).flatMap(header =>
      headerFindings(header, selectedAction?.header_list || [], value.version || '')),
  ].filter(finding => finding.level === 'error').length
  const absoluteHosts = new Set(requestActions.map(action => {
    try {
      return new URL(action.target).host
    } catch {
      return ''
    }
  }).filter(Boolean))
  const sensitiveDefaults = allEntries.filter(entry => enabled(entry) && sensitiveHeader(entry.name))
  const closeBulkEditor = () => {
    setBulkEditor(null)
    setBulkText('')
    setBulkErrors([])
  }
  const importBulkHeaders = () => {
    const result = parseBulkHeaders(bulkText)
    if (result.errors.length > 0) {
      setBulkErrors(result.errors)
      return
    }
    commitEntries([...allEntries, ...result.entries])
    closeBulkEditor()
  }
  const importBulkCookies = () => {
    const result = parseBulkCookies(bulkText)
    if (result.errors.length > 0) {
      setBulkErrors(result.errors)
      return
    }
    commitCookies([
      ...cookies,
      ...result.entries.map(cookie => ({ ...cookie, enabled: true })),
    ])
    closeBulkEditor()
  }

  if (section === 'session') {
    return (
      <div className="http-settings-stack">
        {headerUnitField('Pinned cookies', <section className="http-settings-card" aria-labelledby="pinned-cookie-heading">
          <div className="http-settings-card-heading">
            <div>
              <h5 id="pinned-cookie-heading">Pinned cookies</h5>
              {!(overrideLayer && companionRail) && <p>Use fixed routing or dark-launch cookies that must be sent on every authored request. Cookie-jar cleanup does not remove these values.</p>}
            </div>
            <div className="http-settings-heading-actions">
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => {
                setBulkEditor('cookies')
                setBulkErrors([])
              }}>Paste cookies</button>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => commitCookies([...cookies, { enabled: true, name: '', value: '' }])}>+ Add cookie</button>
            </div>
          </div>
          {bulkEditor === 'cookies' && (
            <div className="http-bulk-editor">
              <label>
                <span>Cookie pairs</span>
                <textarea
                  ref={bulkTextareaRef}
                  value={bulkText}
                  onChange={event => {
                    setBulkText(event.target.value)
                    setBulkErrors([])
                  }}
                  placeholder={'dark-route=blue; feature-preview={{secret.preview_cookie}}\nsession-mode=isolated'}
                />
              </label>
              <p>Paste semicolon- or line-separated <code>name=value</code> pairs, or a complete <code>Cookie:</code> header.</p>
              {bulkErrors.length > 0 && <div className="http-bulk-errors" role="alert">{bulkErrors.map(error => <span key={error}>{error}</span>)}</div>}
              <div className="http-bulk-actions">
                <button type="button" className="btn btn-sm btn-secondary" onClick={closeBulkEditor}>Cancel</button>
                <button type="button" className="btn btn-sm btn-primary" disabled={!bulkText.trim()} onClick={importBulkCookies}>Import cookies</button>
              </div>
            </div>
          )}
          {cookies.length === 0 ? (
            <div className="http-settings-empty">No pinned cookies. Learned response cookies can still be managed by the cookie jar.</div>
          ) : (
            <div className="http-cookie-grid" role="table" aria-label="Pinned cookies">
              <div className="http-cookie-grid-head" role="row">
                <span role="columnheader">Enabled</span><span role="columnheader">Name</span><span role="columnheader">Value</span><span role="columnheader">Actions</span>
              </div>
              {cookies.map((cookie, index) => {
                const { shown, typingError } = cookieRow(cookie, index)
                const finding = typingError || cookieNameError(cookie, cookies)
                return (
                <div className={`http-cookie-grid-row ${finding ? 'invalid' : ''}`} role="row" key={`cookie-${index}`}>
                  <span role="cell"><input aria-label={`Pinned cookie ${index + 1} enabled`} type="checkbox" checked={cookie.enabled} onChange={event => commitCookies(cookies.map((item, itemIndex) => itemIndex === index ? { ...item, enabled: event.target.checked } : item))} /></span>
                  <span role="cell"><input aria-invalid={Boolean(finding)} aria-label={`Pinned cookie ${index + 1} name`} value={shown.name} onChange={event => typeCookie(index, { name: event.target.value, value: shown.value })} onBlur={() => leaveCookie(index)} placeholder="dark-route" /></span>
                  <span role="cell"><input aria-invalid={typingError ? true : undefined} aria-label={`Pinned cookie ${index + 1} value`} type="text" value={shown.value} onChange={event => typeCookie(index, { name: shown.name, value: event.target.value })} onBlur={() => leaveCookie(index)} placeholder="{{secret.dark_cookie}}" /></span>
                  <span role="cell"><button type="button" className="btn-icon danger" aria-label={`Remove pinned cookie ${index + 1}`} onClick={() => removeCookie(index)}>×</button></span>
                  {finding && <span className="http-cookie-finding" role="cell">{finding}</span>}
                </div>
                )
              })}
            </div>
          )}
          {cookies.some(cookie => cookie.value && !cookie.value.includes('{{secret.')) && (
            <div className="http-setting-warning" role="note">Pinned cookie values are sensitive. Prefer a {'{{secret.*}}'} reference.</div>
          )}
        </section>)}

        {!hideBooleanPolicyControls && (
        <section className="http-settings-card" aria-labelledby="session-policy-heading">
          <div className="http-settings-card-heading">
            <div><h5 id="session-policy-heading">Cookie jar & cache lifecycle</h5><p>Control state learned from responses independently from pinned cookies.</p></div>
          </div>
          {/* Tri-state: Default leaves the key unset, so the engine default applies. */}
          <div className="form-grid" data-testid="http-cookie-cache-policy">
            <TriStateField path="config.http.cookies_enabled" value={value.cookies_enabled} onChange={next => onChange({ cookies_enabled: next })}
              hint={<small className="form-hint">Store and send cookies learned from server responses.</small>} />
            <TriStateField path="config.http.clear_cookies_per_iteration" value={value.clear_cookies_per_iteration} disabled={newUserEachIteration} onChange={next => onChange({ clear_cookies_per_iteration: next })}
              hint={<small className="form-hint">Start each iteration without response-created cookie state.</small>} />
            <TriStateField path="config.http.cache_enabled" value={value.cache_enabled} onChange={next => onChange({ cache_enabled: next })}
              hint={<small className="form-hint">Maintain a bounded per-VUser response cache.</small>} />
          </div>
          <div className="scenario-option-grid">
            <label className={`scenario-option-card ${newUserEachIteration ? 'selected' : ''}`} data-catalog-path="config.browser_emulation.cache.new_user_each_iteration">
              <input type="checkbox" checked={newUserEachIteration} onChange={event => onNewUserEachIterationChange?.(event.target.checked)} />
              <div><strong>Simulate a new user each iteration</strong><span>Clear both learned cookies and simulated cache before the next iteration.</span></div>
            </label>
          </div>
        </section>
        )}

        {(onAddRuntimeAction || !overrideLayer) && (
        <section className="http-settings-card" aria-labelledby="runtime-cleanup-heading">
          <div className="http-settings-card-heading">
            <div><h5 id="runtime-cleanup-heading">Precise runtime cleanup</h5><p>Add a native action at the end of the current action list, then move it to the exact lifecycle point you need.</p></div>
          </div>
          {onAddRuntimeAction ? (
            <div className="http-runtime-actions">
              {([
                ['cookie_clear', 'Clear learned cookies'],
                ['cache_clear', 'Clear simulated cache'],
                ['http_connections_close', 'Close idle connections'],
              ] as Array<[HTTPRuntimeActionType, string]>).map(([type, label]) => (
                <button key={type} type="button" className="btn btn-sm btn-secondary" onClick={() => onAddRuntimeAction(type)}>{label}</button>
              ))}
            </div>
          ) : (
            <div className="http-settings-empty">Cleanup actions are authored in the script sequence. Open the script’s Session &amp; cache settings to insert one at an exact step.</div>
          )}
        </section>
        )}
      </div>
    )
  }

  return (
    <div className="http-settings-stack" ref={rootRef}>
      {!(overrideLayer && companionRail) && (
        <div className="http-settings-summary" role="status">
          <span>{formatHTTPSettingsSummary(value, newUserEachIteration)}</span>
          {originLabel && <span className="http-setting-origin">{originLabel}</span>}
        </div>
      )}
      {absoluteHosts.size > 1 && sensitiveDefaults.length > 0 && (
        <div className="http-setting-warning" role="note">
          Sensitive defaults may be sent to {absoluteHosts.size} authored hosts. Use action-level values when credentials are host-specific.
        </div>
      )}

      {headerUnitField('Default request headers', <section className="http-settings-card" aria-labelledby="default-header-heading" data-catalog-path="config.http.default_header_list">
        <div className="http-settings-card-heading">
          <div><h5 id="default-header-heading">Default request headers</h5>{!(overrideLayer && companionRail) && <p>Applied to every authored HTTP request. Action-level headers override matching names.</p>}</div>
          <div className="http-settings-heading-actions">
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => {
              setBulkEditor('headers')
              setBulkErrors([])
            }}>Paste headers</button>
            <button type="button" className="btn btn-sm btn-ghost" onClick={() => commitEntries([...allEntries, { name: '', value: '', enabled: true }])}>+ Add header</button>
          </div>
        </div>
        {bulkEditor === 'headers' && (
          <div className="http-bulk-editor">
            <label>
              <span>Header lines</span>
              <textarea
                ref={bulkTextareaRef}
                value={bulkText}
                onChange={event => {
                  setBulkText(event.target.value)
                  setBulkErrors([])
                }}
                placeholder={'X-Tenant-ID: {{param.tenant_id}}\n-H "X-Feature-Flag: dark-launch"\nAccept: application/json'}
              />
            </label>
            <p>Paste one <code>Name: Value</code> header per line. Repeated names and cURL <code>-H</code>/<code>--header</code> arguments retain their authored order.</p>
            {bulkErrors.length > 0 && <div className="http-bulk-errors" role="alert">{bulkErrors.map(error => <span key={error}>{error}</span>)}</div>}
            <div className="http-bulk-actions">
              <button type="button" className="btn btn-sm btn-secondary" onClick={closeBulkEditor}>Cancel</button>
              <button type="button" className="btn btn-sm btn-primary" disabled={!bulkText.trim()} onClick={importBulkHeaders}>Import headers</button>
            </div>
          </div>
        )}
        <datalist id={suggestionId}>{COMMON_HEADERS.map(name => <option value={name} key={name}>{name}</option>)}</datalist>
        {headers.length === 0 ? (
          <div className="http-settings-empty" data-catalog-path="config.http.default_headers">No custom defaults. Typed browser identity and tracing settings still apply.</div>
        ) : (
          <div className="http-header-grid" role="table" aria-label="Default HTTP headers" data-catalog-path="config.http.default_headers">
            <div className="http-header-grid-head" role="row">
              <span role="columnheader">Enabled</span><span role="columnheader">Name</span><span role="columnheader">Value</span><span role="columnheader">Insert</span><span role="columnheader">Actions</span>
            </div>
            {headers.map((entry, index) => {
              const findings = headerFindings(entry, headers, value.version || '')
              return (
                <div className={`http-header-grid-row ${findings.some(finding => finding.level === 'error') ? 'invalid' : ''}`} role="row" key={`header-${index}-${entry.name}`}>
                  <span role="cell"><input aria-label={`Header ${index + 1} enabled`} type="checkbox" checked={enabled(entry)} onChange={event => replaceHeaderAt(index, { enabled: event.target.checked })} /></span>
                  <span role="cell"><input ref={node => { headerNameRefs.current[index] = node }} aria-invalid={findings.some(finding => finding.level === 'error')} aria-label={`Header ${index + 1} name`} list={suggestionId} value={entry.name} onChange={event => replaceHeaderAt(index, { name: event.target.value })} placeholder="X-Tenant-ID" /></span>
                  <span role="cell"><input aria-label={`Header ${index + 1} value`} type="text" value={entry.value} onChange={event => replaceHeaderAt(index, { value: event.target.value })} placeholder="{{param.tenant_id}}" /></span>
                  <span role="cell">
                    <select aria-label={`Insert template into header ${index + 1}`} value="" onChange={event => {
                      if (!event.target.value) return
                      replaceHeaderAt(index, { value: `${entry.value}${event.target.value}` })
                    }}>
                      <option value="">Template…</option>
                      {TEMPLATE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                    </select>
                  </span>
                  <span role="cell" className="http-header-row-actions">
                    <button type="button" className="btn-icon" disabled={index === 0} aria-label={`Move header ${index + 1} up`} onClick={() => moveHeader(index, -1)}>↑</button>
                    <button type="button" className="btn-icon" disabled={index === headers.length - 1} aria-label={`Move header ${index + 1} down`} onClick={() => moveHeader(index, 1)}>↓</button>
                    <button type="button" className="btn-icon danger" aria-label={`Remove header ${index + 1}`} onClick={() => removeHeaderAt(index)}>×</button>
                  </span>
                  {findings.length > 0 && (
                    <div className="http-header-findings" role="cell">
                      {findings.map((finding, findingIndex) => <span className={finding.level} key={`${finding.message}-${findingIndex}`}>{finding.message}</span>)}
                    </div>
                  )}
                </div>
              )
            })}
          </div>
        )}
      </section>)}

      <section className="http-settings-card" aria-labelledby="typed-default-heading">
        <div className="http-settings-card-heading"><div><h5 id="typed-default-heading">Typed request behavior</h5>{!(overrideLayer && companionRail) && <p>Use dedicated controls for browser identity and trace generation; custom rows above remain authoritative.</p>}</div></div>
        <div className="form-grid">
          {TYPED_REQUEST_FIELDS.map(({ key, label, placeholder, wide }) => overrideLayer
            ? overrideLayer.renderField(`http.${key}`, label, (
              <ClearableTextOverrideInput
                label={label}
                path={`http.${key}`}
                value={overrideLayer.stringOverride(`http.${key}`)}
                inheritsValue={Boolean(overrideLayer.inherited[key])}
                inheritPlaceholder={inheritedPlaceholder(overrideLayer.inherited[key])}
                onChange={next => onChange({ [key]: next })}
              />
            ), wide)
            : <label key={key} className={wide ? 'full-width' : undefined} data-catalog-path={`config.http.${key}`}><span>{label}</span><input value={value[key] || ''} onChange={event => onChange({ [key]: event.target.value || undefined })} placeholder={placeholder} /></label>)}
          {!hideBooleanPolicyControls && (<>
          <TriStateField label="Trace context" path="config.http.traceparent" value={value.traceparent} enabledLabel="Generate / propagate" onChange={next => onChange({ traceparent: next })} />
          <TriStateField label="Generated trace sampling" path="config.http.traceparent_sampled" value={value.traceparent_sampled} enabledLabel="Sampled" disabledLabel="Not sampled" onChange={next => onChange({ traceparent_sampled: next })} />
          </>)}
        </div>
      </section>

      <section className="http-settings-card" aria-labelledby="effective-preview-heading">
        <div className="http-settings-card-heading">
          <div><h5 id="effective-preview-heading">Effective request preview</h5>{!(overrideLayer && companionRail) && <p>Review the winning header layer for the selected request.</p>}</div>
          <button type="button" className="btn btn-sm btn-ghost" onClick={() => setPreviewOpen(open => !open)} aria-expanded={previewOpen}>{previewOpen ? 'Hide preview' : 'Show preview'}</button>
        </div>
        {previewOpen && (
          <div className="http-effective-preview">
            <label><span>Request action</span><select value={previewActionIndex} disabled={requestActions.length === 0} onChange={event => setPreviewActionIndex(Number(event.target.value))}>
              {requestActions.length === 0
                ? <option>No request actions available</option>
                : requestActions.map((action, index) => <option value={index} key={`${action.name}-${index}`}>{action.name || `${action.type} ${action.target}`}</option>)}
            </select></label>
            {selectedAction && (
              <div className="http-preview-request-context" aria-label="Selected request context">
                <strong>{selectedAction.type || 'HTTP'}</strong>
                <code>{selectedAction.target || '(target resolved at runtime)'}</code>
                <span>{value.version ? `HTTP/${value.version}` : 'HTTP version: auto'}</span>
              </div>
            )}
            {previewValidationErrors > 0 && (
              <div className="http-setting-warning" role="note">
                {previewValidationErrors} header validation {previewValidationErrors === 1 ? 'error prevents' : 'errors prevent'} this request from executing. Invalid rows are excluded from the effective preview.
              </div>
            )}
            <div className="http-effective-preview-list" role="list" aria-label="Effective request headers">
              {headerPreview.effective.map((header, index) => (
                <div role="listitem" key={`${header.name}-${index}`}>
                  <code>{header.name}</code>
                  <span>{header.value || '(empty)'}</span>
                  <strong className="http-preview-origin">{header.origin}</strong>
                </div>
              ))}
              {headerPreview.effective.length === 0 && <div className="http-settings-empty">No effective authored or generated headers.</div>}
            </div>
            {headerPreview.suppressed.length > 0 && (
              <details className="http-preview-suppressed">
                <summary>{headerPreview.suppressed.length} overridden or suppressed source{headerPreview.suppressed.length === 1 ? '' : 's'}</summary>
                <div className="http-effective-preview-list" role="list" aria-label="Overridden or suppressed header sources">
                  {headerPreview.suppressed.map((header, index) => (
                    <div role="listitem" key={`${header.origin}-${header.name}-${index}`}>
                      <code>{header.name}</code>
                      <span>{header.value || '(empty)'}</span>
                      <strong className="http-preview-origin">{header.origin} → {header.suppressedBy}</strong>
                    </div>
                  ))}
                </div>
              </details>
            )}
          </div>
        )}
      </section>
    </div>
  )
}
