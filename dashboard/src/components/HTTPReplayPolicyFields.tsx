import type { HTTPConfig } from '../types/scripts'
import { IP_VERSION_OPTIONS } from './runtime-settings/scenarioOverrideOptions'
import { inheritLabel } from './runtimeFieldParsers'
import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { ParsedDraftTextarea } from './ParsedDraftText'

const TOGGLE_OPTIONS = [{ value: 'true', label: 'Enabled' }, { value: 'false', label: 'Disabled' }] as const
const HTML_PARSE_MODE_OPTIONS = [{ value: 'html', label: 'HTML only' }, { value: 'text', label: 'Text except text/xml' }, { value: 'any', label: 'Any content type' }] as const
const AURA_FAILURE_OPTIONS = [{ value: 'require_success', label: 'Require success' }, { value: 'accept_recorded', label: 'Accept the recorded outcome' }] as const

/** One exact MIME type per non-empty line, trimmed. */
const mimeTypeLines = (text: string): string[] => text.split('\n').map(item => item.trim()).filter(Boolean)
const formatMimeTypeLines = (types?: string[]): string => types?.join('\n') ?? ''

/** An inherited value, else the catalog default the engine applies when no layer sets it. */
function inheritedOrDefault(inherited: unknown, key: string): unknown {
  return inherited ?? runtimeConfigField(`config.http.${key}`)?.default
}

type Props = {
  value?: HTTPConfig
  inherited?: HTTPConfig
  onChange: (patch: Partial<HTTPConfig>) => void
  /** `browser`: the one HTTP outcome policy a browser (Playwright) script honors. */
  section: 'timeouts' | 'connection' | 'session' | 'browser'
}

/**
 * What an empty number field means when no layer is inherited: zero (unset)
 * turns most of these policies off, but the read buffer then uses its default
 * chunk and the match limit counts every match.
 */
const EMPTY_NUMBER_PLACEHOLDERS: Partial<Record<string, string>> = {
  receive_buffer_bytes: 'Default (32 KB)',
  content_check_error_limit: '0 (no limit)',
}

/** Shared native HTTP policies for script settings and scenario overrides. */
export function HTTPReplayPolicyFields({ value = {}, inherited, onChange, section }: Props) {
  const number = (key: 'receive_buffer_bytes' | 'max_meta_refresh' | 'content_check_error_limit' | 'page_timeout_ms' | 'cache_max_unused_iterations' | 'challenge_delay_ms', label: string, max: number) => (
    <label data-catalog-path={`config.http.${key}`}><span>{label}</span><input className="settings-input" type="number" min={0} max={max}
      placeholder={inherited ? inheritLabel(inherited[key] ?? 0) : EMPTY_NUMBER_PLACEHOLDERS[key] ?? '0 (disabled)'} value={value[key] ?? ''}
      onChange={event => onChange({ [key]: event.target.value === '' ? undefined : Number(event.target.value) })} /></label>
  )
  const list = (key: 'cache_excluded_mime_types' | 'html_excluded_mime_types', label: string) => (
    <label data-catalog-path={`config.http.${key}`}><span>{label}</span><ParsedDraftTextarea className="settings-input" rows={3} value={value[key]} parse={mimeTypeLines} format={formatMimeTypeLines}
      placeholder={inherited?.[key]?.join('\n') || 'One exact MIME type per line'}
      onValue={next => onChange({ [key]: next })} /></label>
  )
  const toggle = (key: 'http_errors_as_warnings' | 'fail_noncritical_resources' | 'resource_timeout_as_warning' | 'legacy_html_checks' | 'dns_cache', label: string) => <label data-catalog-path={`config.http.${key}`}><span>{label}</span><select className="settings-input" value={value[key] == null ? '' : String(value[key])} onChange={event => onChange({ [key]: event.target.value === '' ? undefined : event.target.value === 'true' })}>
    <option value="">{inherited ? inheritLabel(inheritedOrDefault(inherited[key], key), TOGGLE_OPTIONS) : 'Default'}</option>{TOGGLE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
  </select></label>
  if (section === 'browser') return <>
    {toggle('http_errors_as_warnings', 'HTTP errors as warnings')}
    <div className="form-hint">A page or request answered with a 4xx or 5xx status is recorded as a warning instead of failing the step.</div>
  </>
  if (section === 'timeouts') return <>{number('page_timeout_ms', 'Whole-page timeout (ms)', 3600000)}{number('challenge_delay_ms', 'Digest authentication delay (ms)', 3600000)}<div className="form-hint">Covers the request, redirects, and embedded resources. Zero disables this additional deadline.</div></>
  // Transport & connections: the connection-level policies (catalog group transport_connections).
  if (section === 'connection') return <>
    <label data-catalog-path="config.http.ip_version"><span>IP family</span><select className="settings-input" value={value.ip_version ?? ''}
      onChange={event => onChange({ ip_version: (event.target.value || undefined) as HTTPConfig['ip_version'] })}>
      <option value="">{inherited ? inheritLabel(inherited.ip_version || 'auto', IP_VERSION_OPTIONS) : 'Default (auto)'}</option>
      {IP_VERSION_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select><small>Controls outgoing TCP connections, including connections to proxies.</small></label>
    {toggle('dns_cache', 'Per-VUser DNS cache')}
    {number('receive_buffer_bytes', 'Response read buffer (bytes)', 1048576)}
    <div className="form-hint">DNS entries expire after 60 seconds; system resolver caches remain independent.</div>
  </>
  return <>
    {number('max_meta_refresh', 'Meta-refresh limit per URL', 50)}
    {number('content_check_error_limit', 'Content-check error match limit', 1000)}
    {toggle('http_errors_as_warnings', 'HTTP errors as warnings')}
    {toggle('fail_noncritical_resources', 'Fail on non-critical resource errors')}
    {toggle('resource_timeout_as_warning', 'Resource timeouts as warnings')}
    {toggle('legacy_html_checks', 'Legacy HTML checks')}
    <div className="form-hint">Warnings preserve explicit assertion failures. Legacy checks affect imported HTML checks only.</div>
    <label data-catalog-path="config.http.aura_recorded_failures"><span>Aura actions that failed in the recording</span><select className="settings-input" value={value.aura_recorded_failures ?? ''}
      onChange={event => onChange({ aura_recorded_failures: (event.target.value || undefined) as HTTPConfig['aura_recorded_failures'] })}>
      <option value="">{inherited ? inheritLabel(inherited.aura_recorded_failures || 'require_success', AURA_FAILURE_OPTIONS) : 'Default (require success)'}</option>
      {AURA_FAILURE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select><small>Applies to imported Aura actions that already failed in the recording. Require success fails them and labels the failure as recorded; accepting passes an action that ends in the same state as the recording.</small></label>
    {number('cache_max_unused_iterations', 'Unused iterations before cache eviction', 1000000)}
    {list('cache_excluded_mime_types', 'Do not cache MIME types')}
    <label data-catalog-path="config.http.html_parse_mode"><span>Discover HTML resources in</span><select className="settings-input" value={value.html_parse_mode ?? ''}
      onChange={event => onChange({ html_parse_mode: (event.target.value || undefined) as HTTPConfig['html_parse_mode'] })}>
      <option value="">{inherited ? inheritLabel(inherited.html_parse_mode || 'HTML/XHTML', HTML_PARSE_MODE_OPTIONS) : 'Default (HTML/XHTML)'}</option>
      {HTML_PARSE_MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select></label>
    {list('html_excluded_mime_types', 'Do not discover resources in MIME types')}
    <div className="form-hint">Cache rules require browser cache simulation. Discovery rules require resource downloading; recorded resource URLs remain eligible.</div>
  </>
}
