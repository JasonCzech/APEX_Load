import type { ReactNode } from 'react'

import type { HTTPConfig } from '../types/scripts'
import { IP_VERSION_OPTIONS } from './runtime-settings/scenarioOverrideOptions'
import { inheritLabel, inheritedPlaceholder, parseIntegerInput } from './runtimeFieldParsers'
import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { ScriptValueInheritText } from './runtime-settings/inheritedScriptValue'
import { useInheritedScriptValueAt, useInheritsUnknownScriptValue } from './runtime-settings/inheritedScriptValueState'
import { RuntimeUnitHint } from './MillisecondsInput'
import { ParsedDraftTextarea } from './ParsedDraftText'
import { useRuntimeCompanionRail } from './runtime-settings/RuntimeCompanionRailContext'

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
  /** This layer's config.http (an override layer: only what it sets). */
  value?: HTTPConfig
  /** What the layers below supply; given on an override layer, where an empty field inherits. */
  inherited?: HTTPConfig
  onChange: (patch: Partial<HTTPConfig>) => void
  /** `browser`: the one HTTP outcome policy a browser (Playwright) script honors. */
  section: 'timeouts' | 'connection' | 'session' | 'browser'
  /** Wraps each control with its provenance badge and reset action (an override layer). */
  renderField?: (path: string, label: string, control: ReactNode, wide?: boolean) => ReactNode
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
export function HTTPReplayPolicyFields(props: Props) {
  // On a mount with no single script, an inheriting field resolves to each
  // script's value, unless the row below states that field.
  const companionRail = useRuntimeCompanionRail()
  const scriptValueUnknown = useInheritsUnknownScriptValue(['http'])
  const unknownAt = useInheritedScriptValueAt()
  return <ScriptValueInheritText unknown={scriptValueUnknown} unknownAt={unknownAt}>{replayPolicyFields(props, companionRail)}</ScriptValueInheritText>
}

function replayPolicyFields({ value = {}, inherited, onChange, section, renderField }: Props, companionRail: boolean) {
  const wrap = (key: string, label: string, control: ReactNode, wide?: boolean) => (renderField ? renderField(`http.${key}`, label, control, wide) : control)
  const number = (key: 'receive_buffer_bytes' | 'max_meta_refresh' | 'content_check_error_limit' | 'page_timeout_ms' | 'cache_max_unused_iterations' | 'challenge_delay_ms', label: string, max: number) => wrap(key, label,
    <label key={key} data-inherit-path={`http.${key}`} data-catalog-path={`config.http.${key}`}><span>{label}</span><input className="settings-input" type="number" min={0} max={max} step={1}
      placeholder={inherited ? inheritLabel(inherited[key] ?? 0) : EMPTY_NUMBER_PLACEHOLDERS[key] ?? '0 (disabled)'} value={value[key] ?? ''}
      onChange={event => onChange({ [key]: parseIntegerInput(event.target.value, 0, max) })} /><RuntimeUnitHint path={`http.${key}`} value={value[key]} /></label>,
  )
  // A MIME list on an override layer has three states: inherit (erasing the
  // last entry returns here), this layer's entries, or "Override with no
  // value", an explicit empty list that runs with no exclusions.
  const list = (key: 'cache_excluded_mime_types' | 'html_excluded_mime_types', label: string) => {
    const own = value[key]
    const inheritedList = inherited?.[key] ?? []
    const clearedHere = inherited !== undefined && Array.isArray(own) && own.length === 0
    // An override layer says what it inherits (the example moves to the hint); the
    // script editor, with no layer below, keeps the example.
    const placeholder = inherited === undefined
      ? 'One exact MIME type per line'
      : clearedHere
        ? 'No entries (overrides inherited)'
        : inheritedPlaceholder(inheritedList.join(', '))
    return wrap(key, label, (
      <div key={key} className="runtime-override-input-field" data-inherit-path={`http.${key}`} data-catalog-path={`config.http.${key}`}>
        <label><span>{label}</span><ParsedDraftTextarea className="settings-input" rows={3} value={own} parse={mimeTypeLines} format={formatMimeTypeLines}
          placeholder={placeholder}
          // Typed text stays while it parses to the stored list (Enter, partial lines).
          onValue={entries => onChange({ [key]: !entries?.length && inherited !== undefined ? undefined : entries })} />
        </label>
        {!companionRail && inherited !== undefined && <small className="form-hint">One exact MIME type per line.</small>}
        {inherited !== undefined && own === undefined && inheritedList.length > 0 && (
          <button type="button" className="link-button runtime-override-secret-clear" aria-label={`Override with no value (${label})`} onClick={() => onChange({ [key]: [] })}>
            Override with no value
          </button>
        )}
      </div>
    ), true)
  }
  const toggle = (key: 'http_errors_as_warnings' | 'fail_noncritical_resources' | 'resource_timeout_as_warning' | 'legacy_html_checks' | 'dns_cache', label: string) => wrap(key, label, <label key={key} data-inherit-path={`http.${key}`} data-catalog-path={`config.http.${key}`}><span>{label}</span><select className="settings-input" value={value[key] == null ? '' : String(value[key])} onChange={event => onChange({ [key]: event.target.value === '' ? undefined : event.target.value === 'true' })}>
    <option value="">{inherited ? inheritLabel(inheritedOrDefault(inherited[key], key), TOGGLE_OPTIONS) : 'Default'}</option>{TOGGLE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
  </select></label>)
  if (section === 'browser') return <>
    {toggle('http_errors_as_warnings', 'HTTP errors as warnings')}
    {!companionRail && <div className="form-hint">A page or request answered with a 4xx or 5xx status is recorded as a warning instead of failing the step.</div>}
  </>
  if (section === 'timeouts') return <>{number('page_timeout_ms', 'Whole-page timeout (ms)', 3600000)}{number('challenge_delay_ms', 'Digest authentication delay (ms)', 3600000)}{!companionRail && <div className="form-hint">Covers the request, redirects, and embedded resources. Zero disables this additional deadline.</div>}</>
  // Transport & connections: the connection-level policies (catalog group transport_connections).
  if (section === 'connection') return <>
    {wrap('ip_version', 'IP family', <label key="ip_version" data-inherit-path="http.ip_version" data-catalog-path="config.http.ip_version"><span>IP family</span><select className="settings-input" value={value.ip_version ?? ''}
      onChange={event => onChange({ ip_version: (event.target.value || undefined) as HTTPConfig['ip_version'] })}>
      <option value="">{inherited ? inheritLabel(inherited.ip_version || 'auto', IP_VERSION_OPTIONS) : 'Default (auto)'}</option>
      {IP_VERSION_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select>{!companionRail && <small>Controls outgoing TCP connections, including connections to proxies.</small>}</label>)}
    {toggle('dns_cache', 'Per-VUser DNS cache')}
    {number('receive_buffer_bytes', 'Response read buffer (bytes)', 1048576)}
    {!companionRail && <div className="form-hint">DNS entries expire after 60 seconds; system resolver caches remain independent.</div>}
  </>
  return <>
    {number('max_meta_refresh', 'Meta-refresh limit per URL', 50)}
    {number('content_check_error_limit', 'Content-check error match limit', 1000)}
    {toggle('http_errors_as_warnings', 'HTTP errors as warnings')}
    {toggle('fail_noncritical_resources', 'Fail on non-critical resource errors')}
    {toggle('resource_timeout_as_warning', 'Resource timeouts as warnings')}
    {toggle('legacy_html_checks', 'Legacy HTML checks')}
    {!companionRail && <div className="form-hint">Warnings preserve explicit assertion failures. Legacy checks affect imported HTML checks only.</div>}
    {wrap('aura_recorded_failures', 'Aura actions that failed in the recording', <label key="aura_recorded_failures" data-inherit-path="http.aura_recorded_failures" data-catalog-path="config.http.aura_recorded_failures"><span>Aura actions that failed in the recording</span><select className="settings-input" value={value.aura_recorded_failures ?? ''}
      onChange={event => onChange({ aura_recorded_failures: (event.target.value || undefined) as HTTPConfig['aura_recorded_failures'] })}>
      <option value="">{inherited ? inheritLabel(inherited.aura_recorded_failures || 'require_success', AURA_FAILURE_OPTIONS) : 'Default (require success)'}</option>
      {AURA_FAILURE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select>{!companionRail && <small>Applies to imported Aura actions that already failed in the recording. Require success fails them and labels the failure as recorded; accepting passes an action that ends in the same state as the recording.</small>}</label>, true)}
    {number('cache_max_unused_iterations', 'Unused iterations before cache eviction', 1000000)}
    {list('cache_excluded_mime_types', 'Do not cache MIME types')}
    {wrap('html_parse_mode', 'Discover HTML resources in', <label key="html_parse_mode" data-inherit-path="http.html_parse_mode" data-catalog-path="config.http.html_parse_mode"><span>Discover HTML resources in</span><select className="settings-input" value={value.html_parse_mode ?? ''}
      onChange={event => onChange({ html_parse_mode: (event.target.value || undefined) as HTTPConfig['html_parse_mode'] })}>
      <option value="">{inherited ? inheritLabel(inherited.html_parse_mode || 'HTML/XHTML', HTML_PARSE_MODE_OPTIONS) : 'Default (HTML/XHTML)'}</option>
      {HTML_PARSE_MODE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select></label>)}
    {list('html_excluded_mime_types', 'Do not discover resources in MIME types')}
    {!companionRail && <div className="form-hint">Cache rules require browser cache simulation. Discovery rules require resource downloading; recorded resource URLs remain eligible.</div>}
  </>
}
