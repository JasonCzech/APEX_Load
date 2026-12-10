import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react'
import { helpArticles, helpArticleHash, loadHelpSource, searchHelp, type HelpArticle } from '../helpContent'
import type { HelpAreaID } from '../apiGuideNavigation'
import { useHelpHash } from '../hooks/useHelpHash'
import { formatHelpBuildTime, helpAreaLabel, helpRouteKey, preserveWorkspaceScopeHref } from './helpRouteKey'
import './HelpWorkspace.css'
import { useSectionListKeys } from './ux/useSectionListKeys'

const UTILITY_ARTICLE_IDS = new Set(['capabilities', 'changes', 'support'])
const SEARCH_RESULTS_PAGE_SIZE = 20

export default function HelpWorkspace({
  area,
  activeArticle,
  isAdmin,
  rightRail,
  rightRailCollapsed = false,
  collapseSearchByDefault = false,
  children,
}: {
  area: HelpAreaID
  activeArticle: string
  isAdmin: boolean
  rightRail?: ReactNode
  rightRailCollapsed?: boolean
  collapseSearchByDefault?: boolean
  children: ReactNode
}) {
  const hash = useHelpHash()
  const sidebarRef = useSectionListKeys({ maxHeightProperty: '--help-sidebar-max-height' })
  const searchPanelId = useId()
  const [searchExpanded, setSearchExpanded] = useState(!collapseSearchByDefault)
  useEffect(() => {
    setSearchExpanded(!collapseSearchByDefault)
  }, [collapseSearchByDefault])

  // Utility articles live in More help only, so no entry is listed twice.
  const articles = helpArticles.filter(article => article.area === area && (isAdmin || article.area !== 'admin-guide') && !UTILITY_ARTICLE_IDS.has(article.id))
  const groups = Array.from(new Set(articles.map(article => article.group || 'Articles')))
  const columnsClassName = [
    'help-columns',
    rightRail ? 'has-help-right-rail' : '',
    rightRail && rightRailCollapsed ? 'right-rail-collapsed' : '',
  ].filter(Boolean).join(' ')

  // Keep HelpSearch mounted across article navigation so loaded search sources stay warm.
  return <div className="help-workspace">
    {collapseSearchByDefault && (
      <div className="help-search-disclosure">
        <button
          type="button"
          className="btn btn-secondary btn-sm"
          aria-expanded={searchExpanded}
          aria-controls={searchExpanded ? searchPanelId : undefined}
          onClick={() => setSearchExpanded(expanded => !expanded)}
        >
          {searchExpanded ? 'Hide help search' : 'Search all help articles'}
        </button>
      </div>
    )}
    {(!collapseSearchByDefault || searchExpanded) && (
      <div id={collapseSearchByDefault ? searchPanelId : undefined}>
        <HelpSearch hash={hash} isAdmin={isAdmin} />
      </div>
    )}
    <div className={columnsClassName}>
      {/* The same always-visible section list as Settings and Access. */}
      <aside ref={sidebarRef} className="section-nav help-sidebar">
        <nav aria-label="Help articles">
          {/* Named groups label the list visually; the area heading stays for screen readers. */}
          <h2 className={groups.length > 1 || area === 'general' ? 'sr-only' : undefined}>In this area</h2>
          {groups.map(group => <div className="help-article-group" key={group}>
            {(groups.length > 1 || area === 'general') && <h3>{group}</h3>}
            <ul>{articles.filter(article => (article.group || 'Articles') === group).map(article => <li key={article.id}>
              <a href={helpArticleHash(article)} aria-current={activeArticle === article.id ? 'page' : undefined}>{article.title}</a>
            </li>)}</ul>
          </div>)}
          {area === 'general' && <div className="help-article-group">
            <h3>Interactive reference</h3>
            <ul><li><a href={preserveWorkspaceScopeHref('#/swagger', hash)} aria-current={activeArticle === 'api-reference' ? 'page' : undefined}>API Reference (OpenAPI)</a></li></ul>
          </div>}
        </nav>
        <nav aria-label="Help utilities" className="help-utilities">
          <h3>More help</h3>
          <ul>
            <li><a href={preserveWorkspaceScopeHref('#/docs?guide=user-guide&article=capabilities', hash)} aria-current={activeArticle === 'capabilities' ? 'page' : undefined}>Capabilities &amp; limitations</a></li>
            <li><a href={preserveWorkspaceScopeHref('#/docs?article=changes', hash)} aria-current={activeArticle === 'changes' ? 'page' : undefined}>Changes &amp; version</a></li>
            <li><a href={preserveWorkspaceScopeHref('#/docs?guide=troubleshooting&article=support', hash)} aria-current={activeArticle === 'support' ? 'page' : undefined}>Contact support</a></li>
          </ul>
        </nav>
      </aside>
      <div className="help-reading-pane">{children}</div>
      {rightRail}
    </div>
    <footer className="help-version">
      Documentation bundled with dashboard {__APEXLOAD_UX_VERSION__} · {formatHelpBuildTime(__APEXLOAD_UX_BUILD_TIME__)}. Compare the controller version using the sidebar build information.
      <a href={preserveWorkspaceScopeHref('#/docs?article=changes', hash)}>Review dates, ownership &amp; changes</a>
    </footer>
  </div>
}

function HighlightedSnippet({ text, terms }: { text: string; terms: string[] }) {
  if (!terms.length || !text) return <>{text}</>
  const escaped = Array.from(new Set(terms.map(term => term.trim()).filter(Boolean)))
    .sort((a, b) => b.length - a.length)
    .map(term => term.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
  if (!escaped.length) return <>{text}</>
  const pattern = new RegExp(`(${escaped.join('|')})`, 'gi')
  const parts = text.split(pattern)
  return <>{parts.map((part, index) => (index % 2 === 1 && part ? <mark key={index}>{part}</mark> : part))}</>
}

function HelpSearch({ hash, isAdmin }: { hash: string; isAdmin: boolean }) {
  const [query, setQuery] = useState('')
  const [index, setIndex] = useState<{ article: HelpArticle; source: string }[]>([])
  const [indexScope, setIndexScope] = useState<'none' | 'public' | 'admin'>('none')
  const [loadedAttempt, setLoadedAttempt] = useState(-1)
  const [loading, setLoading] = useState(false)
  const [failed, setFailed] = useState(0)
  const [attempt, setAttempt] = useState(0)
  const [showAllResults, setShowAllResults] = useState(false)
  const expandedFirstLinkRef = useRef<HTMLAnchorElement>(null)
  const focusExpandedRef = useRef(false)
  const routeKey = helpRouteKey(hash)
  const prevRouteKeyRef = useRef(routeKey)
  useEffect(() => {
    if (prevRouteKeyRef.current !== routeKey) {
      prevRouteKeyRef.current = routeKey
      setQuery('')
      setShowAllResults(false)
      focusExpandedRef.current = false
    }
  }, [routeKey])
  useEffect(() => {
    if (!showAllResults || !focusExpandedRef.current) return
    focusExpandedRef.current = false
    expandedFirstLinkRef.current?.focus()
  }, [showAllResults])
  const hasQuery = query.trim().length > 0
  const targetScope: 'public' | 'admin' = isAdmin ? 'admin' : 'public'
  const needsIndexLoad = hasQuery && (indexScope === 'none' || (isAdmin && indexScope !== 'admin') || loadedAttempt !== attempt)
  useEffect(() => {
    if (!needsIndexLoad) {
      setLoading(false)
      return
    }
    let cancelled = false
    const timer = setTimeout(() => {
      setLoading(true)
      const articles = helpArticles.filter(article => isAdmin || article.area !== 'admin-guide')
      void Promise.allSettled(articles.map(async article => ({ article, source: await loadHelpSource(article) }))).then(results => {
        if (cancelled) return
        setIndex(results.flatMap(result => result.status === 'fulfilled' ? [result.value] : []))
        setFailed(results.filter(result => result.status === 'rejected').length)
        setIndexScope(targetScope)
        setLoadedAttempt(attempt)
        setLoading(false)
      })
    }, 150)
    return () => {
      cancelled = true
      clearTimeout(timer)
      setLoading(false)
    }
  }, [needsIndexLoad, isAdmin, attempt, targetScope])
  const visibleIndex = useMemo(() => index.filter(({ article }) => isAdmin || article.area !== 'admin-guide'), [index, isAdmin])
  const results = useMemo(() => searchHelp(visibleIndex, query), [visibleIndex, query])
  const queryTerms = useMemo(() => query.trim().split(/\s+/).filter(Boolean), [query])
  const visibleResults = useMemo(() => (showAllResults ? results : results.slice(0, SEARCH_RESULTS_PAGE_SIZE)), [results, showAllResults])
  const awaitingResults = loading || (!failed && needsIndexLoad && visibleIndex.length === 0)
  const statusText = awaitingResults
    ? 'Searching documentation…'
    : results.length === 1
      ? '1 matching article'
      : `${results.length} matching articles`
  return <section className="help-search" aria-label="Search documentation">
    <label htmlFor="help-search">Search all help articles</label>
    <div className="help-search-input"><input id="help-search" type="search" autoComplete="off" value={query} onChange={event => { setQuery(event.target.value); setShowAllResults(false); focusExpandedRef.current = false }} placeholder="Try replay, permissions, pacing or backup" />
      {query && <button type="button" className="btn btn-secondary" onClick={() => { setQuery(''); setShowAllResults(false); focusExpandedRef.current = false }}>Clear search</button>}
    </div>
    {hasQuery && <div className="help-search-results">
      <p role="status">{statusText}</p>
      {failed > 0 && <p role="alert">Some articles could not be searched. <button type="button" className="btn btn-secondary btn-sm" onClick={() => setAttempt(value => value + 1)}>Retry search</button></p>}
      {!awaitingResults && visibleIndex.length > 0 && results.length === 0 && <p>No matching articles. Try a shorter phrase or use the article navigation.</p>}
      <ul>{visibleResults.map((result, idx) => <li key={result.article.id}>
        <div className="help-search-result-header">
          <a ref={idx === SEARCH_RESULTS_PAGE_SIZE ? expandedFirstLinkRef : undefined} href={helpArticleHash(result.article, result.section)}>{result.article.title}</a>
          <span className="help-search-area-badge">{helpAreaLabel(result.article.area)}</span>
        </div>
        <p><HighlightedSnippet text={result.snippet} terms={queryTerms} /></p>
      </li>)}</ul>
      {results.length > SEARCH_RESULTS_PAGE_SIZE && !showAllResults && (
        <button type="button" className="btn btn-secondary btn-sm help-search-show-all" onClick={() => { focusExpandedRef.current = true; setShowAllResults(true) }}>
          Show all {results.length} matching articles
        </button>
      )}
      <a href={preserveWorkspaceScopeHref(`#/swagger?search=${encodeURIComponent(query)}`, hash)}>Search API operations for “{query}”</a>
    </div>}
  </section>
}
