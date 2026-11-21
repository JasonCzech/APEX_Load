import { lazy, Suspense, useEffect, useMemo, useRef, useState, type RefObject } from 'react'
import { API_GUIDE_DEFAULT_PAGE, helpAreaForPage, isApiGuideContentPageID, type ApiGuideContentPageID, type HelpAreaID } from '../apiGuideNavigation'
import { buildAllowedOperationSet } from '../apiGuideAccess'
import { articleBlocks, articleForSection, helpArticles, helpArticleHash, helpSectionID, loadHelpSource, resolveHelpLink, type HelpArticle } from '../helpContent'
import { useHasTopbarContributionProvider } from '../hooks/TopbarContributionProvider'
import type { DashboardAuthEffectiveAccessResource } from '../types'
import { ApiGuideTopbarToggle } from './ApiGuideTopbarToggle'
import GuideMarkdownArticle from './GuideMarkdownArticle'
import HelpWorkspace from './HelpWorkspace'
import { helpRouteKey, WORKSPACE_SCOPE_PARAMS } from './helpRouteKey'
import LoadingState from './ux/LoadingState'
import { notifyHelpHashSync, useHelpHash } from '../hooks/useHelpHash'
import { useApiGuideTopbarContribution } from './useApiGuideTopbarContribution'
import dslSchemaURL from '../../../docs/dsl.schema.json?url'
import { copyTextToClipboard } from '../utils/clipboardUtils'

const CloudTestParityDashboard = lazy(() => import('./CloudTestParityDashboard'))

type ReplaceDocsRoute = (area: HelpAreaID, articleId: string, section?: string) => void

type Props = {
  activePage?: ApiGuideContentPageID
  defaultArticle?: string
  onNavigate?: (page: 'access') => void
  onReplaceDocsRoute?: ReplaceDocsRoute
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

export default function ApiGuidePage({ activePage = API_GUIDE_DEFAULT_PAGE, defaultArticle, onNavigate, onReplaceDocsRoute, effectiveAccessResources = [], effectiveAccessLoaded = true, effectiveAccessError = false }: Props) {
  const hash = useHelpHash()
  const params = new URLSearchParams(hash.split('?')[1] || '')
  const routedPage = hash.startsWith('#/docs') && isApiGuideContentPageID(params.get('guide')) ? params.get('guide') as ApiGuideContentPageID : activePage
  const operations = useMemo(() => buildAllowedOperationSet(effectiveAccessResources), [effectiveAccessResources])
  const isAdmin = effectiveAccessLoaded && !effectiveAccessError && ['manage_users', 'manage_user_bindings', 'view_user_activity', 'manage_service_accounts', 'manage_system'].some(operation => operations.has(operation))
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
      if (onReplaceDocsRoute) {
        onReplaceDocsRoute(article.area, article.id)
      } else if (window.location.hash !== fallback) {
        window.history.replaceState(window.history.state, '', fallback)
        notifyHelpHashSync()
      }
    } else if (deniedFallbackKey !== '' && currentDocsKey !== deniedFallbackKey) {
      setDeniedFallbackKey('')
    }
  }, [article.area, article.id, currentDocsKey, denied, deniedFallbackKey, onReplaceDocsRoute])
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
  const documentTitle = accessPending ? 'Loading help — Help & documentation' : `${article.title} — Help & documentation`
  useApiGuideTopbarContribution(area, 'Help & documentation', undefined, isAdmin, documentTitle)
  return <div className="page api-guide-page help-page">
    {!hasTopbar && <ApiGuideTopbarToggle active={area} includeAdminGuide={isAdmin} />}
    <HelpWorkspace area={area} activeArticle={article.id} isAdmin={isAdmin}>
      {showDeniedNotice && <p role="status">Administration requires administrative access. Start with the public help articles or contact your administrator.</p>}
      {requested && !match && <p role="status">That article is not in this build. Choose an article below.</p>}
      {accessPending ? <LoadingState what="help access" /> : <HelpArticleContent key={article.id} article={article} section={section} isAdmin={isAdmin} headingRef={articleHeadingRef} onReplaceDocsRoute={onReplaceDocsRoute} />}
      {article.id === 'administration' && <details><summary>CloudTest compatibility and delivery reference</summary><Suspense fallback={<p role="status">Loading compatibility reference…</p>}><CloudTestParityDashboard /></Suspense></details>}
      {article.id === 'authentication' && isAdmin && onNavigate && <button type="button" className="btn btn-secondary" onClick={() => onNavigate('access')}>Open Access</button>}
    </HelpWorkspace>
  </div>
}

function HelpArticleContent({ article, section, isAdmin, headingRef, onReplaceDocsRoute }: { article: HelpArticle; section?: string; isAdmin: boolean; headingRef: RefObject<HTMLHeadingElement>; onReplaceDocsRoute?: ReplaceDocsRoute }) {
  const [state, setState] = useState<{ source?: string; error?: string }>({})
  const [copied, setCopied] = useState('')
  const [controllerURL, setControllerURL] = useState('http://localhost:8080/api/v1')
  useEffect(() => {
    let cancelled = false
    loadHelpSource(article).then(source => { if (!cancelled) setState({ source }) }, () => { if (!cancelled) setState({ error: 'This article could not be loaded. Reload the page to retry, or choose another article.' }) })
    return () => { cancelled = true }
  }, [article])
  const resolvedSection = state.source && section ? helpSectionID(state.source, section) : section
  const resolvedArticle = state.source && section ? articleForSection(article.path, section, state.source) : undefined
  const displayArticle = resolvedArticle && (isAdmin || resolvedArticle.area !== 'admin-guide') ? resolvedArticle : article
  useEffect(() => {
    if (displayArticle.id === article.id && resolvedSection === section) return
    if (onReplaceDocsRoute) {
      onReplaceDocsRoute(displayArticle.area, displayArticle.id, resolvedSection)
      return
    }
    const url = new URL(window.location.href)
    url.hash = canonicalDocsHash(displayArticle.area, displayArticle.id, resolvedSection, url.hash)
    window.history.replaceState(window.history.state, '', url)
    notifyHelpHashSync()
  }, [article.id, displayArticle.id, displayArticle.area, onReplaceDocsRoute, resolvedSection, section])
  const validURL = /^https?:\/\//.test(controllerURL) && (() => { try { const u = new URL(controllerURL); return !u.username && !u.password && !u.search && !u.hash && /^[a-zA-Z0-9:/._~%[\]-]+$/.test(controllerURL) } catch { return false } })()
  const source = state.source && article.id === 'api-overview' && validURL ? state.source.split('http://localhost:8080/api/v1').join(controllerURL.replace(/\/$/, '')) : state.source || ''
  const blocks = useMemo(() => articleBlocks(displayArticle, source), [displayArticle, source])
  return <>
    {/* The section list marks the open article, so its title is for screen readers only. */}
    <header className="help-article-header"><h2 ref={headingRef} tabIndex={-1} className="sr-only">{displayArticle.title}</h2>
      <button type="button" className="btn btn-secondary btn-sm" onClick={async () => {
        const url = `${window.location.href.split('#')[0]}${helpArticleHash(displayArticle, resolvedSection)}`
        setCopied(await copyTextToClipboard(url) ? 'Link copied' : 'Copy unavailable. Copy the address from your browser.')
      }}>Copy article link</button><span role="status">{copied}</span>
    </header>
    {article.id === 'dsl' && <>
      <p>New to APEX Load scripting? Start with <a href="#/docs?guide=user-guide&article=dsl-operator-guide">DSL scripting for LoadRunner & JMeter operators</a> for a worked example and an explanation of how virtual users execute it.</p>
      <p><a href={dslSchemaURL} download="dsl.schema.json">Download the generated DSL JSON schema</a></p>
    </>}
    {article.id === 'api-overview' && <label className="help-controller-url">Controller API URL
      <input type="url" value={controllerURL} onChange={event => setControllerURL(event.target.value)} aria-invalid={!validURL} />
      <span>{validURL ? 'Examples below use this URL. No request is sent.' : 'Enter an HTTP(S) URL without credentials, query parameters or shell characters.'}</span>
    </label>}
    {state.source && section && !resolvedArticle && <p role="status">That section is not available in this build. Choose a section from On this page.</p>}
    {state.error ? <div role="alert"><p>{state.error}</p><button type="button" onClick={() => window.location.reload()}>Reload to retry</button></div> : state.source === undefined ? <p role="status">Loading article…</p> : <GuideMarkdownArticle
      source={source} blocks={blocks} section={resolvedSection}
      sectionHref={id => helpArticleHash(displayArticle, id)}
      resolveLink={href => resolveHelpLink(href, displayArticle, state.source!)}
    />}
    {state.source && <p className="help-article-owner">Maintained by {displayArticle.owner}. <a href="#/docs?article=changes">Review scope & version</a></p>}
  </>
}
