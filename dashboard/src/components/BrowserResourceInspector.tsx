import { useCallback, useState, type FormEvent } from 'react'
import type { BrowserResourcePageQuery } from '../types/browserResourcePage'
import { DEFAULT_BROWSER_RESOURCE_QUERY } from '../types/browserResourcePage'
import { readArchiveBrowserResourcePage } from '../hooks/api/useBrowserResourceApi'
import { useBrowserResourcePage, type BrowserResourcePageLoader } from './useBrowserResourcePage'
import { browserDocumentWaterfall, browserResourceProtocolLabel, browserResourceRowKey } from './browserResourceEvidenceModel'
import BrowserNativeRequestEvidence from './BrowserNativeRequestEvidence'
import BrowserHARDownloads from './BrowserHARDownloads'
import BrowserHAREntryView from './BrowserHAREntryView'
import FieldHelpTip from './ux/FieldHelpTip'
import Notice from './ux/Notice'
import { useInfiniteScrollTrigger } from './ux/useInfiniteScrollTrigger'
import { useBrowserHARList } from '../hooks/useBrowserHARList'
import { downloadArchiveBrowserHAR, harForResourceRow, listArchiveBrowserHARs } from '../hooks/api/useBrowserHARApi'
import './BrowserResourceInspector.css'
import './RunReportDisclosures.css'
import { formatDateTime as formatDisplayDateTime } from '../utils/dateTime'

interface Props {
  testID: string
  projectID: string
  sourceIdentity: string
  loadPage?: BrowserResourcePageLoader
  loadHARList?: typeof listArchiveBrowserHARs
  /** Opens filtered to one document's requests (a browser finding's drill-down). */
  initialDocumentId?: string
  /** Omits outer .tx-section card chrome when mounted inside ArchiveResourceInspectorDisclosure. */
  embedded?: boolean
}
const textFilters = [
  ['action_name', 'Capturing action', 256], ['group', 'Group', 256], ['region', 'Region', 256], ['resource_type', 'Resource type', 64],
  ['source_generation', 'Source generation', 32], ['request_id', 'Native request identity', 128], ['redirect_chain_id', 'Redirect chain identity', 128],
  ['document_id', 'Document identity', 128], ['initiating_action_id', 'Initiating action identity', 128], ['observation_action_id', 'Observation action identity', 128],
  ['origin', 'Exact origin', 512], ['browser_engine', 'Browser engine', 32], ['device_profile', 'Device profile', 128],
] as const
const number = (value: number | undefined, suffix: string) => value === undefined ? 'Unavailable' : `${value.toLocaleString('en-US', { maximumFractionDigits: 6 })}${suffix}`

/** A scope change remounts draft controls as well as retiring asynchronous
 * reads; project/run filters can never carry into another selected archive. */
export default function BrowserResourceInspector(props: Props) {
  return <ResourceInspectorBody key={JSON.stringify([props.testID, props.projectID, props.sourceIdentity, props.initialDocumentId || ''])} {...props} />
}
function ResourceInspectorBody({ testID, projectID, sourceIdentity, loadPage = readArchiveBrowserResourcePage, loadHARList, initialDocumentId, embedded = false }: Props) {
  const [draft, setDraft] = useState<Record<string, string>>(() => (initialDocumentId ? { document_id: initialDocumentId } : {}) as Record<string, string>)
  const [sort, setSort] = useState<BrowserResourcePageQuery['sort_by']>('capture_order')
  const [direction, setDirection] = useState<BrowserResourcePageQuery['sort_dir']>('asc')
  const [query, setQuery] = useState<BrowserResourcePageQuery>(() => ({ ...DEFAULT_BROWSER_RESOURCE_QUERY, ...(initialDocumentId ? { document_id: initialDocumentId } : {}) }))
  const [refreshRevision, setRefreshRevision] = useState(0)
  const { page, loading, error } = useBrowserResourcePage({ testID, projectID, sourceIdentity, query, loadPage, refreshRevision })
  const ready = Boolean(testID && projectID && sourceIdentity)
  const har = useBrowserHARList(ready ? testID : '', loadHARList)
  const [harBusy, setHARBusy] = useState('')
  const [harError, setHARError] = useState('')
  const downloadRowHAR = async (name: string) => {
    setHARBusy(name); setHARError('')
    try { await downloadArchiveBrowserHAR(testID, name) } catch (reason) { setHARError(reason instanceof Error ? reason.message : 'HAR download failed.') } finally { setHARBusy('') }
  }
  const apply = (event: FormEvent) => {
    event.preventDefault()
    const filters = Object.fromEntries(Object.entries(draft).filter(([, value]) => value !== ''))
    setQuery({ ...filters, limit: DEFAULT_BROWSER_RESOURCE_QUERY.limit, sort_by: sort, sort_dir: direction })
    setRefreshRevision(value => value + 1)
  }
  const first = () => { const firstQuery = { ...query }; delete firstQuery.cursor; setQuery(firstQuery); setRefreshRevision(value => value + 1) }
  const resetFilters = () => {
    setDraft({})
    setSort(DEFAULT_BROWSER_RESOURCE_QUERY.sort_by)
    setDirection(DEFAULT_BROWSER_RESOURCE_QUERY.sort_dir)
    setQuery({ ...DEFAULT_BROWSER_RESOURCE_QUERY })
    setRefreshRevision(value => value + 1)
  }
  const hasActiveFilters = query.sort_by !== DEFAULT_BROWSER_RESOURCE_QUERY.sort_by
    || query.sort_dir !== DEFAULT_BROWSER_RESOURCE_QUERY.sort_dir
    || Object.entries(query).some(([key, value]) => key !== 'limit' && key !== 'sort_by' && key !== 'sort_dir' && key !== 'cursor' && Boolean(value))
  // Document → resources: filter the archive to one document's requests.
  // Filters naming a single request or redirect chain would hide the rest of
  // the document, so the drill-down clears them.
  const selectDocument = (document: string) => {
    setDraft(value => { const next: Record<string, string> = { ...value, document_id: document }; delete next.request_id; delete next.redirect_chain_id; return next })
    setQuery(value => { const next: BrowserResourcePageQuery = { ...value, document_id: document }; delete next.cursor; delete next.request_id; delete next.redirect_chain_id; return next })
    setRefreshRevision(value => value + 1)
  }
  const loadMore = useCallback(() => {
    if (!loading && page?.next_cursor && page.next_cursor !== query.cursor) {
      setQuery(value => ({ ...value, cursor: page.next_cursor }))
    }
  }, [loading, page?.next_cursor, query.cursor])
  const { scrollRef: tableScrollRef, handleScroll: handleTableScroll } = useInfiniteScrollTrigger<HTMLDivElement>({
    hasMore: Boolean(page?.next_cursor),
    loading,
    onLoadMore: loadMore,
    contentCount: page?.items.length ?? 0,
  })
  const waterfall = query.document_id && page ? browserDocumentWaterfall(page.items.map((row, index) => ({ key: browserResourceRowKey(JSON.stringify(row.locator), row.browser_evidence), label: row.url || `Resource ${index + 1}`, evidence: row.browser_evidence })), query.document_id) : []
  const waterfallEnd = Math.max(1, ...waterfall.map(row => row.end))
  const waterfallOrigin = Math.min(0, ...waterfall.map(row => row.start))
  const percent = (value: number) => `${(value - waterfallOrigin) / (waterfallEnd - waterfallOrigin) * 100}%`
  const activeAdvancedFilters = textFilters.slice(1).filter(([key]) => Boolean(draft[key])).length + (draft.state ? 1 : 0)
  return <section className={embedded ? 'browser-resource-inspector browser-resource-inspector-embedded' : 'tx-section archive-summary-section browser-resource-inspector'} aria-label="Retained archive resource inspector">
    <div className="archive-section-header archive-section-header-stack"><div><h3 className="chart-title">Retained resource observations</h3>
      <p className="archive-section-copy">
        Filter and inspect retained network-entry observations. Native browser request details appear only when explicitly retained; clock alignment and capture coverage are unavailable.{' '}
        <FieldHelpTip label="About retained resource observations and clocks">
          Legacy captures can include HTTP document resources. Retained observations are not a complete network census, and action capture timestamps remain distinct from native request clocks.
        </FieldHelpTip>
      </p></div></div>
    {!ready ? <p role="status">Run and project context is unavailable.</p> : <>
      <BrowserHARDownloads testID={testID} list={har.list} listError={har.error} archiveMissing={har.archiveMissing} onRetryList={har.reload} />
      {harError && <Notice tone="error" title="The HAR could not be downloaded" details={harError} />}
      {error && (
        <div className="browser-resource-alert" role="alert">
          <span>{error}</span>
          <span className="browser-resource-actions">
            {hasActiveFilters && <button className="btn btn-secondary btn-sm" type="button" onClick={resetFilters}>Clear filters</button>}
            <button className="btn btn-secondary btn-sm" type="button" onClick={first}>Reload resources</button>
          </span>
        </div>
      )}
      <form onSubmit={apply} className="browser-resource-filter-form" aria-label="Archive resource filters">
        <div className="browser-resource-filter-row">
          <label>Capturing action<input value={draft.action_name || ''} maxLength={256} onChange={event => setDraft(value => ({ ...value, action_name: event.target.value }))} /></label>
          <label>Failure classification<select aria-label="Failure classification" value={draft.failure_kind || ''} onChange={event => setDraft(value => ({ ...value, failure_kind: event.target.value }))}><option value="">All retained observations</option>{['http', 'transport', 'timeout', 'canceled', 'body_limit'].map(value => <option key={value} value={value}>{value}</option>)}</select></label>
          <label>Sort retained observations<select aria-label="Sort retained observations" value={sort} onChange={event => setSort(event.target.value as typeof sort)}><option value="capture_order">Capture order</option><option value="duration_ms">Legacy duration</option><option value="native_start_ms">Native request epoch start</option><option value="response_encoded_body">Native encoded body bytes</option></select></label>
          <label>Sort direction<select aria-label="Sort direction" value={direction} onChange={event => setDirection(event.target.value as typeof direction)}><option value="asc">Ascending</option><option value="desc">Descending</option></select></label>
        </div>
        <details className="run-report-subdisclosure">
          <summary>
            <span className="rr-disclosure-title">Exact identity and cohort filters</span>
            {activeAdvancedFilters > 0 && <span className="rr-disclosure-meta"><span className="rr-disclosure-pill">{activeAdvancedFilters} active</span></span>}
          </summary>
          <div className="browser-resource-filter-row">
            {textFilters.slice(1).map(([key, label, maximum]) => <label key={key}>{label}<input value={draft[key] || ''} maxLength={maximum} onChange={event => setDraft(value => ({ ...value, [key]: event.target.value }))} /></label>)}
            <label>Native request state<select aria-label="Native request state" value={draft.state || ''} onChange={event => setDraft(value => ({ ...value, state: event.target.value }))}><option value="">All retained states</option>{['finished', 'failed', 'censored'].map(value => <option key={value}>{value}</option>)}</select></label>
          </div>
          <p>Identity filters match the source's opaque identities exactly. Capturing action names are separate from initiating and observation action identities.</p>
        </details>
        <div className="browser-resource-actions" aria-label="Archive resource actions">
          <button className="btn btn-secondary btn-sm" type="submit">Apply resource filters</button>
          <button className="btn btn-secondary btn-sm" type="button" onClick={first}>Reload resources</button>
        </div>
      </form>
      {loading && <p role="status">Loading retained resource observations…</p>}
      {page && <>
        <p role="status">{page.population.availability === 'retained_observations'
          ? `Showing ${page.items.length} retained observations. ${page.population.matched_retained_observations!.toLocaleString()} match these filters out of ${page.population.retained_entry_observations!.toLocaleString()} retained entry observations.`
          : 'The archive resource projection is unavailable.'}</p>
        <p>Source: {page.source_format} · {page.source_timestamp_precision} · {page.source_integrity === 'verified_manifest_and_artifact' ? 'Manifest and artifact integrity verified' : 'Legacy scan fingerprint; producer integrity is unverified'}{page.source_revision ? <> · <code className="browser-resource-source-revision">{page.source_revision}</code></> : null}.</p>
        {query.document_id && <section className="browser-document-waterfall" aria-label="Document request waterfall">
          <h4>Requests of document {query.document_id} on this page</h4>
          <p>Bars start at each request's native start relative to the document's time origin. Hatched spans are time the browser attributed to no phase. The protocol column and each bar's left edge show the negotiated HTTP version.</p>
          {waterfall.length ? <ul>{waterfall.map(row => <li key={row.key}>
            <span className="browser-resource-url">{row.label}</span>
            <span className={`browser-document-waterfall-protocol protocol-${row.protocol ?? 'unknown'}`}>{row.protocolLabel}</span>
            <span className="browser-document-waterfall-track" data-protocol={row.protocol ?? 'unknown'} aria-label={`${row.label}: ${row.protocolLabel}, starts ${row.start.toFixed(1)} ms, ends ${row.end.toFixed(1)} ms after the document origin`}>
              {row.gaps.map((gap, index) => <span key={`gap-${index}`} className="browser-document-waterfall-gap" style={{ left: percent(gap.start), width: `calc(${percent(gap.end)} - ${percent(gap.start)})` }} />)}
              {row.segments.map(segment => <span key={segment.name} className={`browser-document-waterfall-phase phase-${segment.name}`} title={segment.name.replace('_', ' ')} style={{ left: percent(segment.start), width: `calc(${percent(segment.end)} - ${percent(segment.start)})` }} />)}
            </span>
          </li>)}</ul> : <p>No request on this page carries a document-relative start for this document.</p>}
        </section>}
        {page.items.length ? <div ref={tableScrollRef} onScroll={handleTableScroll} role="region" aria-label="Retained archive resources table" tabIndex={0} className="browser-resource-table-scroll"><table className="tx-table" data-table-pagination="off"><thead><tr>
          <th scope="col">Resource</th><th scope="col">Type / status / protocol</th><th scope="col">Legacy duration / transfer</th><th scope="col">Capturing action / cohort</th><th scope="col">Inspection</th>
        </tr></thead><tbody>{page.items.map((row, index) => <tr key={browserResourceRowKey(JSON.stringify(row.locator), row.browser_evidence)}>
          <td className="browser-resource-url">{row.url || 'Unavailable'}</td><td>{row.resource_type || 'Unavailable'} / {row.status_code ?? 'Unavailable'}{row.failure_kind ? ` · ${row.failure_kind}` : ''}<br />{row.browser_evidence ? browserResourceProtocolLabel(row.browser_evidence) : 'Protocol unavailable'}</td>
          <td>{number(row.duration_ms, ' ms')} / {number(row.bytes_received, ' B')}</td><td>{row.action_name || 'Unavailable'}<br />{[row.group, row.region, row.device_profile, row.device_platform, row.browser_engine].filter(Boolean).join(' / ') || 'Unavailable'}</td>
          <td><details><summary>Inspect retained resource {index + 1}</summary>
            <dl className="browser-resource-details"><dt>Capture locator</dt><dd>Transaction {row.locator.transaction_ordinal}, resource {row.locator.resource_ordinal}, {row.locator.branch}</dd>
              <dt>Captured by action at</dt><dd>{formatDisplayDateTime(row.timestamp, { timeZone: 'UTC', milliseconds: true, fallback: 'Unavailable' })} · {row.timestamp_precision}</dd><dt>Page URL</dt><dd>{row.page_url || 'Unavailable'}</dd><dt>Method</dt><dd>{row.method || 'Unavailable'}</dd></dl>
            {row.browser_evidence ? <BrowserNativeRequestEvidence evidence={row.browser_evidence} onSelectDocument={selectDocument} /> : <p>Native request evidence: {row.evidence_state}. Request identity and phases remain unavailable.</p>}
            {har.list?.can_download && (() => {
              const item = harForResourceRow(har.list, row.browser_evidence?.source_generation)
              return item && <button type="button" className="btn btn-secondary btn-sm" disabled={harBusy !== ''} onClick={() => void downloadRowHAR(item.name)}>{harBusy === item.name ? 'Downloading…' : `Download the ${item.fidelity} HAR holding this request`}</button>
            })()}
            {har.list?.can_download && row.browser_evidence?.request_id && <BrowserHAREntryView testID={testID} requestID={row.browser_evidence.request_id} onDownload={name => void downloadRowHAR(name)} />}
          </details></td>
        </tr>)}</tbody></table></div> : <p>{page.population.availability === 'unavailable' ? 'No resource projection was retained.' : 'No retained observations match these filters.'}</p>}
      </>}
    </>}
  </section>
}
