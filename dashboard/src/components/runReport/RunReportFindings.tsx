import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { FINDINGS_VISIBLE, INSIGHT_RULE_LABELS, type FindingJump, type FindingSeverity, type RankedFinding, type ReportInsightNotEvaluated } from './findingsModel'

const SEVERITY: Record<FindingSeverity, { label: string; tone: string; weight: number }> = {
  major: { label: 'Major', tone: 'danger', weight: 3 },
  minor: { label: 'Minor', tone: 'warning', weight: 2 },
  info: { label: 'Info', tone: 'muted', weight: 1 },
}

const SECTION_AREA_LABELS: Record<string, string> = {
  verdict: 'Verdict',
  performance: 'Performance',
  time: 'Where time goes',
  errors: 'Errors',
  infrastructure: 'Infrastructure',
  browser: 'Browser',
  device: 'Device',
  comparison: 'Baseline comparison',
  setup: 'Setup & evidence',
}

type FindingsSortKey = 'rank' | 'severity' | 'area' | 'finding' | 'action'
type SortDir = 'asc' | 'desc'

const DEFAULT_SORT_DIR: Record<FindingsSortKey, SortDir> = {
  rank: 'asc',
  severity: 'desc',
  area: 'asc',
  finding: 'asc',
  action: 'asc',
}

interface IndexedFinding {
  finding: RankedFinding
  rank: number
  area: string
}

function areaLabelForFinding(finding: RankedFinding): string {
  const section = finding.jump?.section
  if (section) return SECTION_AREA_LABELS[section] ?? section
  return finding.curated ? 'Analyst note' : 'Verdict'
}

function compareIndexedFindings(left: IndexedFinding, right: IndexedFinding, key: FindingsSortKey, dir: SortDir): number {
  let delta = 0
  switch (key) {
    case 'rank':
      delta = left.rank - right.rank
      break
    case 'severity':
      delta = (SEVERITY[left.finding.severity]?.weight ?? 0) - (SEVERITY[right.finding.severity]?.weight ?? 0)
      break
    case 'area':
      delta = left.area.localeCompare(right.area)
      break
    case 'finding':
      delta = left.finding.sentence.localeCompare(right.finding.sentence)
      break
    case 'action': {
      const leftLabel = left.finding.jump?.label ?? ''
      const rightLabel = right.finding.jump?.label ?? ''
      if (Boolean(leftLabel) !== Boolean(rightLabel)) {
        delta = leftLabel ? -1 : 1
      } else {
        delta = leftLabel.localeCompare(rightLabel)
      }
      break
    }
  }
  if (delta === 0) return left.rank - right.rank
  return dir === 'asc' ? delta : -delta
}

interface Props {
  /** Null while the report loads. */
  findings: RankedFinding[] | null
  onJump: (jump: FindingJump) => void
  /** The insight checks the server could not run, each with its reason; kept out of the list. */
  notEvaluated?: readonly ReportInsightNotEvaluated[]
}

/** The Verdict's ranked list of findings inside a fixed-height, lazy-loading, sortable table. */
export default function RunReportFindings({ findings, onJump, notEvaluated = [] }: Props) {
  const [sortKey, setSortKey] = useState<FindingsSortKey>('rank')
  const [sortDir, setSortDir] = useState<SortDir>('asc')
  const [visibleCount, setVisibleCount] = useState(FINDINGS_VISIBLE)
  const scrollContainerRef = useRef<HTMLDivElement | null>(null)
  const sentinelRef = useRef<HTMLTableRowElement | null>(null)

  const findingsSignature = findings ? `${findings.length}:${findings[0]?.id ?? ''}:${findings[findings.length - 1]?.id ?? ''}` : ''
  useEffect(() => {
    setVisibleCount(FINDINGS_VISIBLE)
    if (scrollContainerRef.current) scrollContainerRef.current.scrollTop = 0
  }, [findingsSignature])

  const indexedFindings = useMemo<IndexedFinding[]>(
    () => (findings ?? []).map((finding, index) => ({
      finding,
      rank: index + 1,
      area: areaLabelForFinding(finding),
    })),
    [findings],
  )

  const severityCounts = useMemo(() => {
    const counts: Record<FindingSeverity, number> = { major: 0, minor: 0, info: 0 }
    for (const entry of indexedFindings) {
      counts[entry.finding.severity] = (counts[entry.finding.severity] ?? 0) + 1
    }
    return counts
  }, [indexedFindings])

  const sortedFindings = useMemo(
    () => [...indexedFindings].sort((left, right) => compareIndexedFindings(left, right, sortKey, sortDir)),
    [indexedFindings, sortDir, sortKey],
  )

  const visibleFindings = useMemo(
    () => sortedFindings.slice(0, visibleCount),
    [sortedFindings, visibleCount],
  )

  const hasMore = sortedFindings.length > visibleFindings.length

  const loadMore = useCallback(() => {
    setVisibleCount(current => Math.min(sortedFindings.length, current + FINDINGS_VISIBLE))
  }, [sortedFindings.length])

  useEffect(() => {
    if (!hasMore || typeof IntersectionObserver === 'undefined') return undefined
    const root = scrollContainerRef.current
    const target = sentinelRef.current
    if (!root || !target) return undefined
    const observer = new IntersectionObserver(
      entries => {
        if (entries.some(entry => entry.isIntersecting)) loadMore()
      },
      { root, rootMargin: '0px 0px 24px 0px' },
    )
    observer.observe(target)
    return () => observer.disconnect()
  }, [hasMore, loadMore, visibleFindings.length])

  const handleScroll = useCallback(() => {
    if (!hasMore) return
    const el = scrollContainerRef.current
    if (!el) return
    if (el.scrollHeight - el.scrollTop - el.clientHeight <= 32) {
      loadMore()
    }
  }, [hasMore, loadMore])

  const toggleSort = (key: FindingsSortKey) => {
    if (sortKey === key) {
      setSortDir(prev => (prev === 'asc' ? 'desc' : 'asc'))
    } else {
      setSortKey(key)
      setSortDir(DEFAULT_SORT_DIR[key])
    }
    setVisibleCount(FINDINGS_VISIBLE)
    if (scrollContainerRef.current) scrollContainerRef.current.scrollTop = 0
  }

  const ariaSortFor = (key: FindingsSortKey): 'ascending' | 'descending' | 'none' => {
    if (sortKey !== key) return 'none'
    return sortDir === 'asc' ? 'ascending' : 'descending'
  }

  const sortIndicator = (key: FindingsSortKey) => {
    if (sortKey !== key) return '↕'
    return sortDir === 'asc' ? '↑' : '↓'
  }

  return (
    <section className="run-report-panel run-report-findings" aria-label="Findings">
      <div className="run-report-findings-header">
        <div className="run-report-findings-title-group">
          <h2>Findings</h2>
          {findings && findings.length > 0 && (
            <div className="run-report-findings-badges">
              {(['major', 'minor', 'info'] as const).map(level =>
                severityCounts[level] > 0 ? (
                  <span key={level} className={`rr-disclosure-pill ${SEVERITY[level].tone}`}>
                    {severityCounts[level].toLocaleString()} {SEVERITY[level].label}
                  </span>
                ) : null,
              )}
            </div>
          )}
        </div>
        {findings && findings.length > 0 && (
          <span className="run-report-findings-count" role="status">
            {hasMore
              ? `Showing ${visibleFindings.length.toLocaleString()} of ${sortedFindings.length.toLocaleString()}`
              : `${sortedFindings.length.toLocaleString()} ${sortedFindings.length === 1 ? 'finding' : 'findings'}`}
          </span>
        )}
      </div>

      {!findings ? (
        <p className="run-report-muted">Findings will appear when the report loads.</p>
      ) : findings.length === 0 ? (
        <p className="run-report-findings-empty">No findings</p>
      ) : (
        <div
          ref={scrollContainerRef}
          className="run-report-findings-scroll"
          data-testid="run-report-findings-scroll"
          onScroll={handleScroll}
        >
          <table className="run-report-findings-table">
            <thead>
              <tr>
                <th className="run-report-finding-col-rank" aria-sort={ariaSortFor('rank')}>
                  <button
                    type="button"
                    className={`run-report-findings-th-sort ${sortKey === 'rank' ? 'active' : ''}`}
                    aria-label="Sort by priority rank"
                    onClick={() => toggleSort('rank')}
                  >
                    <span>#</span>
                    <span aria-hidden="true">{sortIndicator('rank')}</span>
                  </button>
                </th>
                <th className="run-report-finding-col-severity" aria-sort={ariaSortFor('severity')}>
                  <button
                    type="button"
                    className={`run-report-findings-th-sort ${sortKey === 'severity' ? 'active' : ''}`}
                    onClick={() => toggleSort('severity')}
                  >
                    <span>Severity</span>
                    <span aria-hidden="true">{sortIndicator('severity')}</span>
                  </button>
                </th>
                <th className="run-report-finding-col-area" aria-sort={ariaSortFor('area')}>
                  <button
                    type="button"
                    className={`run-report-findings-th-sort ${sortKey === 'area' ? 'active' : ''}`}
                    onClick={() => toggleSort('area')}
                  >
                    <span>Area</span>
                    <span aria-hidden="true">{sortIndicator('area')}</span>
                  </button>
                </th>
                <th className="run-report-finding-col-text" aria-sort={ariaSortFor('finding')}>
                  <button
                    type="button"
                    className={`run-report-findings-th-sort ${sortKey === 'finding' ? 'active' : ''}`}
                    onClick={() => toggleSort('finding')}
                  >
                    <span>Finding</span>
                    <span aria-hidden="true">{sortIndicator('finding')}</span>
                  </button>
                </th>
                <th className="run-report-finding-col-action" aria-sort={ariaSortFor('action')}>
                  <button
                    type="button"
                    className={`run-report-findings-th-sort right ${sortKey === 'action' ? 'active' : ''}`}
                    onClick={() => toggleSort('action')}
                  >
                    <span>Action</span>
                    <span aria-hidden="true">{sortIndicator('action')}</span>
                  </button>
                </th>
              </tr>
            </thead>
            <tbody>
              {visibleFindings.map(entry => {
                const { finding, rank, area } = entry
                const severity = SEVERITY[finding.severity] ?? SEVERITY.major
                return (
                  <tr key={finding.id} data-finding-id={finding.id} className={`run-report-finding-row severity-${finding.severity}`}>
                    <td className="run-report-finding-col-rank">{rank}</td>
                    <td className="run-report-finding-col-severity">
                      <span className={`rr-disclosure-pill ${severity.tone}`}>{severity.label}</span>
                    </td>
                    <td className="run-report-finding-col-area">
                      <span className="run-report-finding-area-pill">{area}</span>
                    </td>
                    <td className="run-report-finding-col-text">
                      <div className="run-report-finding-body">
                        {finding.curated && <span className="ux-type-chip">Analyst</span>}
                        <span className="run-report-finding-sentence">{finding.sentence}</span>
                      </div>
                    </td>
                    <td className="run-report-finding-col-action">
                      {finding.jump ? (
                        <button type="button" className="btn btn-secondary btn-sm" onClick={() => onJump(finding.jump!)}>
                          {finding.jump.label}
                        </button>
                      ) : (
                        <span className="run-report-muted">—</span>
                      )}
                    </td>
                  </tr>
                )
              })}
              {hasMore && (
                <tr ref={sentinelRef} className="run-report-findings-sentinel-row" data-testid="findings-lazy-sentinel">
                  <td colSpan={5}>
                    <div className="run-report-findings-sentinel">
                      <span className="run-report-muted">
                        Scroll to load more ({(sortedFindings.length - visibleFindings.length).toLocaleString()} remaining)
                      </span>
                      <button type="button" className="btn btn-ghost btn-sm" onClick={loadMore}>
                        Load more ({(sortedFindings.length - visibleFindings.length).toLocaleString()} remaining)
                      </button>
                    </div>
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      )}

      {findings && notEvaluated.length > 0 && (
        <details className="run-report-subdisclosure run-report-findings-not-evaluated">
          <summary>
            <span className="rr-disclosure-title">{notEvaluated.length === 1 ? '1 check was not evaluated' : `${notEvaluated.length.toLocaleString()} checks were not evaluated`}</span>
          </summary>
          <ul>
            {notEvaluated.map(rule => <li key={rule.id}><strong>{INSIGHT_RULE_LABELS[rule.id] ?? rule.id}</strong>: {rule.reason}</li>)}
          </ul>
        </details>
      )}
    </section>
  )
}
