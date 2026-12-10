import { lazy, Suspense, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { API_GUIDE_DEFAULT_PAGE, helpAreaForPage, isApiGuideContentPageID, type ApiGuideContentPageID } from '../apiGuideNavigation'
import { buildAllowedOperationSet } from '../apiGuideAccess'
import { articleBlocks, articleForSection, helpArticles, helpArticleHash, helpSectionID, loadHelpSource, resolveHelpLink } from '../helpContent'
import { useHasTopbarContributionProvider } from '../hooks/TopbarContributionProvider'
import type { DashboardAuthEffectiveAccessResource } from '../types'
import { ApiGuideTopbarToggle } from './ApiGuideTopbarToggle'
import GuideMarkdownArticle from './GuideMarkdownArticle'
import { buildArticleOutline } from './helpArticleOutline'
import HelpWorkspace from './HelpWorkspace'
import LazyLoadBoundary from './LazyLoadBoundary'
import { useHelpRightRailState } from './helpRightRailModel'
import { helpAreaLabel, helpRouteKey, WORKSPACE_SCOPE_PARAMS } from './helpRouteKey'
import LoadingState from './ux/LoadingState'
import { notifyHelpHashSync, useHelpHash } from '../hooks/useHelpHash'
import { useApiGuideTopbarContribution } from './useApiGuideTopbarContribution'
import dslSchemaURL from '../../../docs/dsl.schema.json?url'
import { copyTextToClipboard } from '../utils/clipboardUtils'
import { settingsHref } from './settingsNavigation'

const CloudTestParityDashboard = lazy(() => import('./CloudTestParityDashboard'))
const HelpRightRail = lazy(() => import('./HelpRightRail'))

type Props = {
  activePage?: ApiGuideContentPageID
  defaultArticle?: string
  onNavigate?: (page: 'access') => void
  onReplaceRoute?: (nextHash: string) => void
  effectiveAccessResources?: DashboardAuthEffectiveAccessResource[]
  effectiveAccessLoaded?: boolean
  effectiveAccessError?: boolean
}
function canonicalDocsHash(area: string, articleId: string, section?: string, currentHash = ''): string {
  const currentParams = new URLSearchParams(currentHash.split('?')[1] || '')
  const params = new URLSearchParams()
  if (area && area !== API_GUIDE_DEFAULT_PAGE) params.set('guide', area)
  params.set('article', articleId)
  if (section) params.set('section', section)
  for (const scopeKey of WORKSPACE_SCOPE_PARAMS) {
    const value = currentParams.get(scopeKey)
    if (value) params.set(scopeKey, value)
  }
  return `#/docs?${params}`
}

export default function ApiGuidePage({ activePage = API_GUIDE_DEFAULT_PAGE, defaultArticle, onNavigate, onReplaceRoute, effectiveAccessResources = [], effectiveAccessLoaded = true, effectiveAccessError = false }: Props) {
  const hash = useHelpHash()
  const params = new URLSearchParams(hash.split('?')[1] || '')
  const routedPage = hash.startsWith('#/docs') && isApiGuideContentPageID(params.get('guide')) ? params.get('guide') as ApiGuideContentPageID : activePage
  const operations = useMemo(() => buildAllowedOperationSet(effectiveAccessResources), [effectiveAccessResources])
  const canUseAccessWorkspace = effectiveAccessLoaded && !effectiveAccessError && ['manage_users', 'manage_user_bindings', 'view_user_activity', 'manage_service_accounts'].some(operation => operations.has(operation))
  const canManageSystem = effectiveAccessLoaded && !effectiveAccessError && operations.has('manage_system')
  const isAdmin = canUseAccessWorkspace || canManageSystem
  const canAccessSecurityPolicies = effectiveAccessLoaded && !effectiveAccessError && (
    canManageSystem ||
    operations.has('manage_domains') ||
    operations.has('manage_projects')
  )
  const canOpenSettings = effectiveAccessLoaded && !effectiveAccessError && (
    canAccessSecurityPolicies ||
    (operations.has('view_audit') && operations.has('view_system'))
  )
  const requested = params.get('article') || (routedPage === 'mcp' ? 'mcp' : routedPage === 'authentication' ? 'authentication' : defaultArticle)
  const match = helpArticles.find(article => article.id === requested)
  const requestsAdmin = (match?.area || helpAreaForPage(routedPage)) === 'admin-guide'
  // Pending access is not a denial: preserve the deep link until its decision
  // arrives, without loading or rendering protected article content.
  const accessPending = requestsAdmin && !effectiveAccessLoaded && !effectiveAccessError
  const denied = requestsAdmin && !accessPending && !isAdmin
  const area = denied || accessPending ? 'getting-started' : match?.area || helpAreaForPage(routedPage)
  const article = (!denied && !accessPending && match) || helpArticles.find(article => article.area === area)!
  // A denied admin article falls back to public help using the router's canonical URL
  // format so AppShell does not immediately rewrite the hash and drop the notice.
  const currentDocsKey = helpRouteKey(hash)
  const [deniedFallbackKey, setDeniedFallbackKey] = useState('')
  useEffect(() => {
    if (denied) {
      const fallback = canonicalDocsHash(article.area, article.id, undefined, window.location.hash)
      setDeniedFallbackKey(helpRouteKey(fallback))
      if (onReplaceRoute) {
        onReplaceRoute(fallback)
      } else if (window.location.hash !== fallback) {
        window.history.replaceState(window.history.state, '', fallback)
        notifyHelpHashSync()
      }
    } else if (deniedFallbackKey !== '' && currentDocsKey !== deniedFallbackKey) {
      setDeniedFallbackKey('')
    }
  }, [article.area, article.id, currentDocsKey, denied, deniedFallbackKey, onReplaceRoute])
  const showDeniedNotice = denied || (deniedFallbackKey !== '' && currentDocsKey === deniedFallbackKey)
  const section = denied ? undefined : params.get('section') || undefined
  const articleHeadingRef = useRef<HTMLHeadingElement>(null)
  const prevRouteRef = useRef<{ articleId: string; section?: string } | null>(null)
  useEffect(() => {
    if (accessPending) return
    const prev = prevRouteRef.current
    prevRouteRef.current = { articleId: article.id, section }
    if (!prev || section) return
    if (prev.articleId === article.id && !prev.section) return
    const frame = requestAnimationFrame(() => {
      const active = document.activeElement
      if (!active || active === document.body || active === document.documentElement) {
        articleHeadingRef.current?.focus({ preventScroll: true })
      }
    })
    return () => cancelAnimationFrame(frame)
  }, [accessPending, article.id, section])
  const hasTopbar = useHasTopbarContributionProvider()
  const { collapsed: railCollapsed, toggleCollapsed: toggleRailCollapsed, isDesktopWide } = useHelpRightRailState()

  const controllerUrlId = useId()
  const controllerHintId = `${controllerUrlId}-hint`
  const [sourceState, setSourceState] = useState<{ articleId?: string; source?: string; error?: string }>({})
  const [copiedState, setCopiedState] = useState<{ articleId: string; message: string }>({ articleId: '', message: '' })
  const [controllerURL, setControllerURL] = useState('http://localhost:8080/api/v1')

  useEffect(() => {
    if (accessPending) return
    let cancelled = false
    loadHelpSource(article).then(
      loadedSource => { if (!cancelled) setSourceState({ articleId: article.id, source: loadedSource }) },
      () => { if (!cancelled) setSourceState({ articleId: article.id, error: 'This article could not be loaded. Reload the page to retry, or choose another article.' }) },
    )
    return () => { cancelled = true }
  }, [accessPending, article])

  const currentSource = !accessPending && sourceState.articleId === article.id ? sourceState.source : undefined
  const currentError = !accessPending && sourceState.articleId === article.id ? sourceState.error : undefined
  const resolvedSection = currentSource && section ? helpSectionID(currentSource, section) : section
  const resolvedArticle = currentSource && section ? articleForSection(article.path, section, currentSource) : undefined
  const displayArticle = resolvedArticle && (isAdmin || resolvedArticle.area !== 'admin-guide') ? resolvedArticle : article

  useEffect(() => {
    if (accessPending) return
    if (displayArticle.id === article.id && resolvedSection === section) return
    const nextHash = canonicalDocsHash(displayArticle.area, displayArticle.id, resolvedSection, window.location.hash)
    if (onReplaceRoute) {
      onReplaceRoute(nextHash)
      return
    }
    const url = new URL(window.location.href)
    url.hash = nextHash
    window.history.replaceState(window.history.state, '', url)
    notifyHelpHashSync()
  }, [accessPending, article.id, displayArticle.id, displayArticle.area, onReplaceRoute, resolvedSection, section])

  const validURL = /^https?:\/\//.test(controllerURL) && (() => { try { const u = new URL(controllerURL); return !u.username && !u.password && !u.search && !u.hash && /^[a-zA-Z0-9:/._~%[\]-]+$/.test(controllerURL) } catch { return false } })()
  const source = currentSource && article.id === 'api-overview' && validURL
    ? currentSource.split('http://localhost:8080/api/v1').join(controllerURL.replace(/\/$/, ''))
    : currentSource || ''
  const canLinkTables = canManageSystem && displayArticle.id === DATA_MODEL_ARTICLE
  const browsableTables = useDatabaseBrowserTables(canLinkTables)
  const tableHref = useCallback(
    (name: string) => (browsableTables?.has(name) ? settingsHref('database', hash, name) : undefined),
    [browsableTables, hash],
  )
  const blocks = useMemo(() => articleBlocks(displayArticle, source), [displayArticle, source])
  const articleOutline = useMemo(() => buildArticleOutline(blocks), [blocks])
  const hasDesktopRightOutline = isDesktopWide && !railCollapsed && articleOutline.headings.length > 1
  const copied = copiedState.articleId === displayArticle.id ? copiedState.message : ''

  const handleCopyArticleLink = useCallback(async () => {
    const url = `${window.location.href.split('#')[0]}${helpArticleHash(displayArticle, resolvedSection)}`
    const ok = await copyTextToClipboard(url)
    setCopiedState({
      articleId: displayArticle.id,
      message: ok ? 'Link copied' : 'Copy unavailable. Copy the address from your browser.',
    })
  }, [displayArticle, resolvedSection])

  const documentTitle = accessPending ? 'Loading help — Help & documentation' : `${displayArticle.title} — Help & documentation`
  useApiGuideTopbarContribution(area, 'Help & documentation', undefined, isAdmin, documentTitle)

  const rightRailQuickAction = displayArticle.id === 'dsl' ? (
    <a className="btn btn-secondary btn-sm" href={dslSchemaURL} download="dsl.schema.json">
      Download DSL JSON schema
    </a>
  ) : undefined

  const rightRail = !accessPending ? (
    <LazyLoadBoundary title="The help companion panel could not be loaded.">
      <Suspense fallback={null}>
        <HelpRightRail
          collapsed={railCollapsed}
          onToggleCollapsed={toggleRailCollapsed}
          isDesktopWide={isDesktopWide}
          mode={{
            kind: 'article',
            article: displayArticle,
            headings: articleOutline.headings,
            outline: articleOutline.outline,
            sectioned: articleOutline.sectioned,
            activeSection: resolvedSection,
            sectionHref: id => helpArticleHash(displayArticle, id),
            onCopyLink: handleCopyArticleLink,
            copyStatus: copied,
            isAdmin,
            canOpenSettings,
            canManageSystem,
            canAccessSecurityPolicies,
            canUseAccessWorkspace,
            currentHash: hash,
            quickActionSlot: rightRailQuickAction,
          }}
        />
      </Suspense>
    </LazyLoadBoundary>
  ) : undefined

  return <div className="page api-guide-page help-page">
    {!hasTopbar && <ApiGuideTopbarToggle active={area} includeAdminGuide={isAdmin} />}
    <HelpWorkspace
      area={area}
      activeArticle={article.id}
      isAdmin={isAdmin}
      rightRail={rightRail}
      rightRailCollapsed={railCollapsed}
    >
      {showDeniedNotice && <p role="status">Administration requires administrative access. Start with the public help articles or contact your administrator.</p>}
      {requested && !match && <p role="status">That article is not in this build. Choose an article below.</p>}
      {accessPending ? <LoadingState what="help access" /> : <>
        {/* The section list marks the open article, so its title is for screen readers only. */}
        <header className="help-article-header">
          <h2 ref={articleHeadingRef} tabIndex={-1} className="sr-only">{displayArticle.title}</h2>
          <span className="help-article-eyebrow">
            {helpAreaLabel(displayArticle.area)}{displayArticle.group ? ` · ${displayArticle.group}` : ''}
          </span>
          <div className="help-article-header-actions">
            <button type="button" className="btn btn-secondary btn-sm" onClick={handleCopyArticleLink}>Copy article link</button>
            <span role="status">{copied}</span>
          </div>
        </header>
        {article.id === 'dsl' && <>
          <p>New to APEX Load scripting? Start with <a href="#/docs?guide=user-guide&article=dsl-operator-guide">DSL scripting for LoadRunner &amp; JMeter operators</a> for a worked example and an explanation of how virtual users execute it.</p>
          <p><a href={dslSchemaURL} download="dsl.schema.json">Download the generated DSL JSON schema</a></p>
        </>}
        {article.id === 'api-overview' && <div className="help-controller-url">
          <label htmlFor={controllerUrlId}>Controller API URL</label>
          <input id={controllerUrlId} type="url" value={controllerURL} onChange={event => setControllerURL(event.target.value)} aria-invalid={!validURL} aria-describedby={controllerHintId} />
          <span id={controllerHintId}>{validURL ? 'Examples below use this URL. No request is sent.' : 'Enter an HTTP(S) URL without credentials, query parameters or shell characters.'}</span>
        </div>}
        {currentSource && section && !resolvedArticle && <p role="status">That section is not available in this build. Choose a section from On this page.</p>}
        {currentError ? (
          <div role="alert"><p>{currentError}</p><button type="button" className="btn btn-secondary btn-sm" onClick={() => window.location.reload()}>Reload to retry</button></div>
        ) : currentSource === undefined ? (
          <p role="status">Loading article…</p>
        ) : (
          <GuideMarkdownArticle
            source={source}
            blocks={blocks}
            section={resolvedSection}
            sectionHref={id => helpArticleHash(displayArticle, id)}
            resolveLink={href => resolveHelpLink(href, displayArticle, currentSource)}
            codeHref={canLinkTables && browsableTables ? tableHref : undefined}
            hideInlineToc={hasDesktopRightOutline}
          />
        )}
        {currentSource && <p className="help-article-owner">Maintained by {displayArticle.owner}. <a href="#/docs?article=changes">Review scope &amp; version</a></p>}
      </>}
      {article.id === 'administration' && (
        <details className="help-embedded-reference">
          <summary>CloudTest compatibility and delivery reference</summary>
          <div className="help-embedded-reference-body">
            <LazyLoadBoundary title="The compatibility reference table could not be loaded.">
              <Suspense fallback={<p role="status">Loading compatibility reference…</p>}>
                <CloudTestParityDashboard />
              </Suspense>
            </LazyLoadBoundary>
          </div>
        </details>
      )}
      {article.id === 'authentication' && isAdmin && onNavigate && <button type="button" className="btn btn-secondary" onClick={() => onNavigate('access')}>Open Access</button>}
    </HelpWorkspace>
  </div>
}

// The data model article links each table to the database browser for people
// who can open it: system administrators, while the controller has the browser
// on. The browser's API module loads only then, outside the shell bundle.
const DATA_MODEL_ARTICLE = 'data-model'

function useDatabaseBrowserTables(enabled: boolean): ReadonlySet<string> | null {
  const [tables, setTables] = useState<ReadonlySet<string> | null>(null)
  useEffect(() => {
    if (!enabled) {
      setTables(null)
      return
    }
    let cancelled = false
    void (async () => {
      try {
        const { databaseBrowserApi } = await import('./databaseBrowserModel')
        const caps = await databaseBrowserApi.capabilities()
        if (cancelled || !caps.enabled) return
        const catalog = await databaseBrowserApi.tables()
        if (!cancelled) setTables(new Set(catalog.tables.map(table => table.name)))
      } catch {
        // Without the browser the names stay plain text.
      }
    })()
    return () => { cancelled = true }
  }, [enabled])
  return tables
}
