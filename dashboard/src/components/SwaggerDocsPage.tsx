import HelpWorkspace from './HelpWorkspace'
import { useHelpRightRailState } from './helpRightRailModel'
import { helpRouteKey, preserveWorkspaceScopeHref, WORKSPACE_SCOPE_PARAMS } from './helpRouteKey'
import { notifyHelpHashSync, useHelpHash } from '../hooks/useHelpHash'
import { ApiGuideTopbarToggle } from './ApiGuideTopbarToggle'
import { useHasTopbarContributionProvider } from '../hooks/TopbarContributionProvider'
import { lazy, memo, Suspense, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { loadApiEndpointCatalog, loadSwaggerYaml } from '../apiDocsClient'
import { buildEndpointCatalogMap, endpointCatalogKey, type ApiEndpointCatalog, type ApiEndpointCatalogRoute } from '../apiEndpointCatalog'
import { buildAllowedOperationSet, canShowEndpointForDocs, classifyEndpointForDocs } from '../apiGuideAccess'
import type { DashboardAuthEffectiveAccessResource } from '../types'
import { useApiGuideTopbarContribution } from './useApiGuideTopbarContribution'
import { parseSwaggerDocument, type SwaggerOperation, type SwaggerDocument } from './swaggerDocsParser'

import { canSaveApiResourceViaBridge, saveApiResourceViaBridge } from '../desktop/desktopFiles'
import { downloadTextFile } from '../utils/fileUtils'
import SwaggerOperationDetail from './SwaggerOperationDetail'
import LazyLoadBoundary from './LazyLoadBoundary'

const HelpRightRail = lazy(() => import('./HelpRightRail'))

const SWAGGER_METHOD_OPTIONS = ['ALL', 'GET', 'POST', 'PUT', 'PATCH', 'DELETE'] as const
type SwaggerMethodFilter = (typeof SWAGGER_METHOD_OPTIONS)[number]
const MAX_EXPAND_VISIBLE = 50

function swaggerOperationKey(operation: SwaggerOperation): string {
  return `${operation.method}-${operation.path}-${operation.operationId}`
}

function parseSwaggerHashFilters(rawHash: string): {
  query: string
  category: string
  method: SwaggerMethodFilter
  myAccessOnly: boolean
} {
  const params = new URLSearchParams(rawHash.split('?')[1] || '')
  const rawCategory = params.get('category')?.slice(0, 80) || ''
  const rawMethod = params.get('method')?.toUpperCase() || ''
  const method: SwaggerMethodFilter = (SWAGGER_METHOD_OPTIONS as readonly string[]).includes(rawMethod) && rawMethod !== 'ALL'
    ? rawMethod as SwaggerMethodFilter
    : 'ALL'
  return {
    query: params.get('search')?.slice(0, 240) || '',
    category: rawCategory && rawCategory !== 'all' ? rawCategory : 'all',
    method,
    myAccessOnly: params.get('access') === 'my',
  }
}

function buildSwaggerHash(
  filters: { query: string; category: string; method: SwaggerMethodFilter; myAccessOnly: boolean },
  currentHash = '',
): string {
  const currentParams = new URLSearchParams(currentHash.split('?')[1] || '')
  const params = new URLSearchParams()
  if (filters.query) params.set('search', filters.query.slice(0, 240))
  if (filters.category && filters.category !== 'all') params.set('category', filters.category.slice(0, 80))
  if (filters.method !== 'ALL') params.set('method', filters.method)
  if (filters.myAccessOnly) params.set('access', 'my')
  for (const key of WORKSPACE_SCOPE_PARAMS) {
    const value = currentParams.get(key)
    if (value) params.set(key, value)
  }
  const queryString = params.toString()
  return queryString ? `#/swagger?${queryString}` : '#/swagger'
}

function stripMarkdown(value: string) {
  return value
    .replace(/\*\*/g, '')
    .replace(/`/g, '')
    .replace(/\[(.*?)\]\(.*?\)/g, '$1')
    .trim()
}

function operationMatches(operation: SwaggerOperation, query: string, category: string, method: SwaggerMethodFilter) {
  const matchesMethod = method === 'ALL' || operation.method.toUpperCase() === method
  if (!matchesMethod) return false
  const matchesCategory = category === 'all' || operation.category === category
  if (!matchesCategory) return false
  const normalizedQuery = query.trim().toLowerCase()
  if (!normalizedQuery) return true
  return [
    operation.method,
    operation.path,
    operation.category,
    operation.summary,
    operation.description,
    operation.operationId,
    operation.roles,
    ...operation.tags,
  ].join(' ').toLowerCase().includes(normalizedQuery)
}

function groupByCategory(operations: OperationCatalogJoin[]) {
  return operations.reduce<Record<string, OperationCatalogJoin[]>>((groups, operationJoin) => {
    const category = operationJoin.operation.category
    groups[category] = groups[category] || []
    groups[category].push(operationJoin)
    return groups
  }, {})
}

function descriptionLines(description: string) {
  return description
    .split(/\n+/)
    .map(stripMarkdown)
    .filter(Boolean)
}

type SwaggerDocsPageProps = {
  onReplaceRoute?: (nextHash: string) => void
  effectiveAccessResources?: DashboardAuthEffectiveAccessResource[]
  effectiveAccessLoaded?: boolean
  effectiveAccessError?: boolean
}

type OperationCatalogJoin = {
  operation: SwaggerOperation
  catalogRoute?: ApiEndpointCatalogRoute
}

type SwaggerDocsState = {
  swaggerYaml: string
  catalog: ApiEndpointCatalog
}

export default function SwaggerDocsPage({
  onReplaceRoute,
  effectiveAccessResources = [],
  effectiveAccessLoaded = true,
  effectiveAccessError = false,
}: SwaggerDocsPageProps) {
  const filterIdPrefix = useId()
  const searchInputId = `${filterIdPrefix}-search`
  const categorySelectId = `${filterIdPrefix}-category`
  const myAccessCheckboxId = `${filterIdPrefix}-access`
  const [docsState, setDocsState] = useState<SwaggerDocsState | null>(null)
  const [loadError, setLoadError] = useState('')
  const [loadAttempt, setLoadAttempt] = useState(0)
  const [downloadMessage, setDownloadMessage] = useState('')
  const document = useMemo(() => parseSwaggerDocument(docsState?.swaggerYaml || ''), [docsState?.swaggerYaml])
  const categories = useMemo(() => Array.from(new Set(document.operations.map(operation => operation.category))).sort(), [document.operations])
  const hash = useHelpHash()
  const hasTopbar = useHasTopbarContributionProvider()
  const { collapsed: railCollapsed, toggleCollapsed: toggleRailCollapsed, isDesktopWide } = useHelpRightRailState()
  const initialFilters = useMemo(() => parseSwaggerHashFilters(hash), [hash])
  const [query, setQuery] = useState(initialFilters.query)
  const [category, setCategory] = useState(initialFilters.category)
  const [method, setMethod] = useState<SwaggerMethodFilter>(initialFilters.method)
  const [myAccessOnly, setMyAccessOnly] = useState(initialFilters.myAccessOnly)
  const [openKeys, setOpenKeys] = useState<Set<string>>(() => new Set())

  const routeKey = helpRouteKey(hash)
  const prevRouteKeyRef = useRef(routeKey)
  const pendingLocalRouteKeysRef = useRef<string[]>([])
  useEffect(() => {
    if (prevRouteKeyRef.current === routeKey) return
    prevRouteKeyRef.current = routeKey
    const matchIdx = pendingLocalRouteKeysRef.current.indexOf(routeKey)
    if (matchIdx >= 0) {
      pendingLocalRouteKeysRef.current.splice(0, matchIdx + 1)
      return
    }
    pendingLocalRouteKeysRef.current = []
    const parsed = parseSwaggerHashFilters(hash)
    setQuery(parsed.query)
    setCategory(parsed.category)
    setMethod(parsed.method)
    setMyAccessOnly(parsed.myAccessOnly)
    setOpenKeys(new Set())
    window.document.querySelector('.main-content')?.scrollTo?.({ top: 0, behavior: 'instant' })
  }, [hash, routeKey])

  const commitFilters = useCallback((next: { query: string; category: string; method: SwaggerMethodFilter; myAccessOnly: boolean }) => {
    const normalizedQuery = next.query.slice(0, 240)
    const normalized = normalizedQuery === next.query ? next : { ...next, query: normalizedQuery }
    const nextHash = buildSwaggerHash(normalized, window.location.hash)
    const nextRouteKey = helpRouteKey(nextHash)
    if (nextRouteKey === prevRouteKeyRef.current) {
      pendingLocalRouteKeysRef.current = []
    } else {
      pendingLocalRouteKeysRef.current.push(nextRouteKey)
      if (pendingLocalRouteKeysRef.current.length > 16) {
        pendingLocalRouteKeysRef.current.shift()
      }
    }
    setQuery(normalized.query)
    setCategory(normalized.category)
    setMethod(normalized.method)
    setMyAccessOnly(normalized.myAccessOnly)
    if (onReplaceRoute) {
      onReplaceRoute(nextHash)
      return
    }
    if (window.location.hash !== nextHash) {
      window.history.replaceState(window.history.state, '', nextHash)
      notifyHelpHashSync()
    }
  }, [onReplaceRoute])

  const allowedOperations = useMemo(() => buildAllowedOperationSet(effectiveAccessResources), [effectiveAccessResources])
  const endpointCatalogByKey = useMemo(
    () => buildEndpointCatalogMap(docsState?.catalog.routes ?? []),
    [docsState?.catalog.routes],
  )
  const operationsWithCatalog = useMemo<OperationCatalogJoin[]>(() => (
    document.operations.map(operation => ({
      operation,
      catalogRoute: endpointCatalogByKey.get(endpointCatalogKey(operation.method, operation.path)),
    }))
  ), [document.operations, endpointCatalogByKey])

  const accessEligibleCount = useMemo(() => (
    operationsWithCatalog.filter(({ catalogRoute }) =>
      catalogRoute ? canShowEndpointForDocs(catalogRoute, allowedOperations) : false,
    ).length
  ), [allowedOperations, operationsWithCatalog])

  const filteredOperations = useMemo(
    () => operationsWithCatalog
      .filter(({ operation }) => operationMatches(operation, query, category, method))
      .filter(({ catalogRoute }) => !myAccessOnly || (catalogRoute ? canShowEndpointForDocs(catalogRoute, allowedOperations) : false)),
    [allowedOperations, category, method, myAccessOnly, operationsWithCatalog, query],
  )
  const groupedOperations = useMemo(() => groupByCategory(filteredOperations), [filteredOperations])
  const categoryStats = useMemo(() => {
    const totals = new Map<string, number>()
    const matching = new Map<string, number>()
    for (const { operation, catalogRoute } of operationsWithCatalog) {
      totals.set(operation.category, (totals.get(operation.category) || 0) + 1)
      const matchesNonCategory = operationMatches(operation, query, 'all', method)
        && (!myAccessOnly || (catalogRoute ? canShowEndpointForDocs(catalogRoute, allowedOperations) : false))
      if (matchesNonCategory) {
        matching.set(operation.category, (matching.get(operation.category) || 0) + 1)
      }
    }
    return categories.map(name => ({
      name,
      count: matching.get(name) || 0,
      totalCount: totals.get(name) || 0,
    }))
  }, [allowedOperations, categories, method, myAccessOnly, operationsWithCatalog, query])

  const handleToggleOperation = useCallback((opKey: string, nextOpen: boolean) => {
    setOpenKeys(prev => {
      if (prev.has(opKey) === nextOpen) return prev
      const next = new Set(prev)
      if (nextOpen) next.add(opKey)
      else next.delete(opKey)
      return next
    })
  }, [])

  const filteredKeys = useMemo(
    () => filteredOperations.map(({ operation }) => swaggerOperationKey(operation)),
    [filteredOperations],
  )
  const hasActiveFilters = Boolean(query.trim() || category !== 'all' || method !== 'ALL' || myAccessOnly)
  const anyVisibleExpanded = filteredKeys.some(key => openKeys.has(key))
  const canExpandVisible = filteredKeys.length > 0 && filteredKeys.length <= MAX_EXPAND_VISIBLE
  const handleDownloadOpenApi = useCallback(async () => {
    if (!docsState) return
    try {
      const outcome = canSaveApiResourceViaBridge()
        ? await saveApiResourceViaBridge('/api/v1/docs/swagger.yaml', 'apexload-openapi.yaml')
        : await downloadTextFile(docsState.swaggerYaml, 'apexload-openapi.yaml', 'application/yaml')
      if (outcome === 'unavailable') throw new Error('The native save bridge became unavailable. Try the download again.')
      setDownloadMessage(outcome === 'cancelled' ? 'Download cancelled.' : outcome === 'saved' ? 'OpenAPI document saved.' : 'OpenAPI download started.')
    } catch (error) { setDownloadMessage(error instanceof Error ? error.message : 'OpenAPI download failed.') }
  }, [docsState])
  // Mirror ApiGuidePage's "any administrator" gate so the admin-only guide chip stays
  // visible while navigating across the shared API-guide toggle from the Swagger tab.
  const isAdmin = effectiveAccessLoaded && !effectiveAccessError && ['manage_users', 'manage_user_bindings', 'view_user_activity', 'manage_service_accounts', 'manage_system']
    .some(operation => allowedOperations.has(operation))
  useApiGuideTopbarContribution('swagger', 'Help & documentation', undefined, isAdmin, 'API Reference (OpenAPI) — Help & documentation')

  useEffect(() => {
    let cancelled = false
    setLoadError('')
    Promise.all([loadSwaggerYaml(), loadApiEndpointCatalog()])
      .then(([swaggerYaml, catalog]) => {
        if (cancelled) return
        setDocsState({ swaggerYaml, catalog })
      })
      .catch(error => {
        if (cancelled) return
        setDocsState(null)
        setLoadError(error instanceof Error ? error.message : 'API documentation could not be loaded.')
      })
    return () => {
      cancelled = true
    }
  }, [loadAttempt])
  useEffect(() => { window.document.querySelector('.main-content')?.scrollTo?.({ top: 0, behavior: 'instant' }) }, [])

  const rightRail = (
    <LazyLoadBoundary title="The API reference companion panel could not be loaded.">
      <Suspense fallback={null}>
        <HelpRightRail
          collapsed={railCollapsed}
          onToggleCollapsed={toggleRailCollapsed}
          isDesktopWide={isDesktopWide}
          mode={{
            kind: 'swagger',
            title: docsState ? document.title : 'APEX Load API',
            version: docsState ? document.version : '',
            serverUrl: docsState ? document.serverUrl : '',
            totalOperations: docsState ? document.operations.length : 0,
            filteredCount: docsState ? filteredOperations.length : 0,
            categories: docsState ? categoryStats : [],
            selectedCategory: category,
            onSelectCategory: nextCategory => commitFilters({ query, category: nextCategory, method, myAccessOnly }),
            onDownloadOpenApi: handleDownloadOpenApi,
            downloadDisabled: !docsState,
            downloadStatus: downloadMessage,
            accessSummary: {
              accessible: accessEligibleCount,
              total: operationsWithCatalog.length,
              loaded: effectiveAccessLoaded,
              error: effectiveAccessError,
            },
          }}
        />
      </Suspense>
    </LazyLoadBoundary>
  )

  return (
    <div className="page swagger-docs-page help-page">
      {!hasTopbar && <ApiGuideTopbarToggle active="swagger" includeAdminGuide={isAdmin} />}
      <HelpWorkspace
        area="general"
        activeArticle="api-reference"
        isAdmin={isAdmin}
        rightRail={rightRail}
        rightRailCollapsed={railCollapsed}
        collapseSearchByDefault
      >
      <h2 className="sr-only">API Reference (OpenAPI)</h2>
      {!docsState && (
        <section className="api-guide-callout">
          <h3>{loadError ? 'API docs unavailable' : 'Loading API docs'}</h3>
          <p role={loadError ? 'alert' : 'status'}>{loadError || 'Loading the controller-backed OpenAPI document and endpoint catalog.'}</p>
          {loadError && <button type="button" className="btn btn-secondary btn-sm" onClick={() => setLoadAttempt(value => value + 1)}>Retry API reference</button>}
        </section>
      )}

      {docsState && (
        <>
      <section className="swagger-docs-hero" aria-labelledby="swagger-docs-title">
        <div>
          <h3 id="swagger-docs-title">{document.title}</h3>
          <p>{document.serverUrl || 'http://localhost:8080'} · API schema version {document.version || '1.0.0'} (separate from the application build)</p>
        </div>
        <div className="swagger-docs-stats">
          <div><span>Operations</span><strong>{document.operations.length}</strong></div>
          <div><span>Categories</span><strong>{categories.length}</strong></div>
          <div><span>Auth</span><strong>Bearer, API key, OIDC</strong></div>
        </div>
      </section>

      <div className="swagger-reference-links">
        <button className="btn btn-secondary btn-sm" type="button" disabled={!docsState} onClick={handleDownloadOpenApi}>Download OpenAPI</button>
        <a href={preserveWorkspaceScopeHref('#/docs?guide=general&article=authentication', hash)}>Authentication guide</a>
        <a href={preserveWorkspaceScopeHref('#/docs?guide=general&article=api-workflows', hash)}>API workflow examples</a>
      </div>
      <span role="status">{downloadMessage}</span>
      <section className="swagger-docs-controls" aria-label="Swagger documentation filters">
        <label htmlFor={searchInputId}>
          <span>Search APIs</span>
          <input id={searchInputId} value={query} onChange={event => commitFilters({ query: event.target.value, category, method, myAccessOnly })} placeholder="Search method, path, category, role…" />
        </label>
        <label htmlFor={categorySelectId}>
          <span>Category</span>
          <select id={categorySelectId} value={category} onChange={event => commitFilters({ query, category: event.target.value, method, myAccessOnly })}>
            <option value="all">All categories</option>
            {categories.map(nextCategory => <option key={nextCategory} value={nextCategory}>{nextCategory}</option>)}
          </select>
        </label>
        <div className="swagger-docs-access-filter">
          <span className="swagger-docs-filter-heading">Access</span>
          <label className="swagger-docs-checkbox" htmlFor={myAccessCheckboxId}>
            <input
              id={myAccessCheckboxId}
              type="checkbox"
              checked={myAccessOnly}
              disabled={!effectiveAccessLoaded || effectiveAccessError}
              onChange={event => commitFilters({ query, category, method, myAccessOnly: event.target.checked })}
            />
            <span>My access only</span>
          </label>
        </div>
        <div className="swagger-docs-toolbar-row">
          <div className="swagger-method-filters" role="group" aria-label="Filter by HTTP method">
            {SWAGGER_METHOD_OPTIONS.map(option => (
              <button
                key={option}
                type="button"
                className="swagger-method-pill"
                aria-pressed={method === option}
                onClick={() => commitFilters({ query, category, method: option, myAccessOnly })}
              >
                {option === 'ALL' ? 'All methods' : option}
              </button>
            ))}
          </div>
          <div className="swagger-toolbar-actions">
            {hasActiveFilters && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => commitFilters({ query: '', category: 'all', method: 'ALL', myAccessOnly: false })}
              >
                Clear filters
              </button>
            )}
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              aria-expanded={anyVisibleExpanded}
              disabled={!anyVisibleExpanded && !canExpandVisible}
              onClick={() => {
                if (anyVisibleExpanded) setOpenKeys(new Set())
                else if (canExpandVisible) setOpenKeys(new Set(filteredKeys))
              }}
            >
              {anyVisibleExpanded ? 'Collapse all' : 'Expand visible'}
            </button>
            {!anyVisibleExpanded && filteredKeys.length > MAX_EXPAND_VISIBLE && (
              <span className="swagger-expand-hint">Narrow to {MAX_EXPAND_VISIBLE} or fewer routes to expand all.</span>
            )}
          </div>
        </div>
      </section>

      <section className="swagger-docs-results">
        <div className="api-guide-section-header">
          <h3 className="sr-only">API Reference</h3>
          <p>
            <span role="status">{filteredOperations.length} endpoint{filteredOperations.length === 1 ? '' : 's'} shown.</span>{' '}
            All registered routes are included by default. Expand an endpoint for request examples, body schemas, response formats, and authentication. Examples use placeholder values; copying a request does not execute it.
          </p>
        </div>
        {filteredOperations.length === 0 ? (
          <div className="api-guide-callout">
            <h3>No APIs found</h3>
            <p>Clear the search or choose another category to see the generated OpenAPI endpoints.</p>
            {hasActiveFilters && (
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={() => commitFilters({ query: '', category: 'all', method: 'ALL', myAccessOnly: false })}
              >
                Clear filters
              </button>
            )}
          </div>
        ) : Object.entries(groupedOperations).map(([group, operations]) => (
          <div className="swagger-docs-tag-group" key={group}>
            <h4>{group}</h4>
            <div className="swagger-docs-operation-list">
              {operations.map(({ operation, catalogRoute }) => {
                const opKey = swaggerOperationKey(operation)
                return (
                  <SwaggerOperationCard
                    key={opKey}
                    opKey={opKey}
                    open={openKeys.has(opKey)}
                    onToggle={handleToggleOperation}
                    operation={operation}
                    document={document}
                    catalogRoute={catalogRoute}
                    allowedOperations={allowedOperations}
                    effectiveAccessLoaded={effectiveAccessLoaded}
                    effectiveAccessError={effectiveAccessError}
                  />
                )
              })}
            </div>
          </div>
        ))}
      </section>
        </>
      )}
      </HelpWorkspace>
    </div>
  )
}

const SwaggerOperationCard = memo(function SwaggerOperationCard({
  opKey,
  open,
  onToggle,
  operation,
  document,
  catalogRoute,
  allowedOperations,
  effectiveAccessLoaded,
  effectiveAccessError,
}: {
  opKey: string
  open: boolean
  onToggle: (opKey: string, nextOpen: boolean) => void
  operation: SwaggerOperation
  document: SwaggerDocument
  catalogRoute?: ApiEndpointCatalogRoute
  allowedOperations: Set<string>
  effectiveAccessLoaded: boolean
  effectiveAccessError: boolean
}) {
  return (
    <details className="swagger-operation-card" open={open} onToggle={event => onToggle(opKey, event.currentTarget.open)}>
      <summary>
        <span className={`swagger-method swagger-method-${operation.method.toLowerCase()}`}>{operation.method}</span>
        <code>{operation.path}</code>
        <strong>{operation.summary}</strong>
        {renderAccessBadge(catalogRoute, allowedOperations, effectiveAccessLoaded, effectiveAccessError)}
      </summary>
      {open && (
        <div className="swagger-operation-detail">
          {descriptionLines(operation.description).map((line, index) => <p key={`${index}:${line}`}>{line}</p>)}
          <dl>
            <div>
              <dt>Operation ID</dt>
              <dd><code>{operation.operationId || 'n/a'}</code></dd>
            </div>
            <div>
              <dt>Access control</dt>
              <dd>{operation.roles || 'Public or inherited'}</dd>
            </div>
            <div>
              <dt>Category</dt>
              <dd>{operation.category || catalogRoute?.category}</dd>
            </div>
            <div>
              <dt>OpenAPI tags</dt>
              <dd>{operation.tags.length ? operation.tags.join(', ') : 'None'}</dd>
            </div>
          </dl>
          <SwaggerOperationDetail operation={operation} document={document} />
        </div>
      )}
    </details>
  )
})

function renderAccessBadge(
  catalogRoute: ApiEndpointCatalogRoute | undefined,
  allowedOperations: Set<string>,
  effectiveAccessLoaded: boolean,
  effectiveAccessError: boolean,
) {
  if (!catalogRoute) return <span className="swagger-access-badge swagger-access-muted">Unmatched</span>
  if (catalogRoute.path === '/metrics') {
    return <span className="swagger-access-badge swagger-access-muted">Conditional auth</span>
  }
  const visibility = classifyEndpointForDocs(catalogRoute)
  if (!visibility.classified) return <span className="swagger-access-badge swagger-access-muted">Unclassified</span>
  if (visibility.operations.length === 0) {
    return catalogRoute.public
      ? <span className="swagger-access-badge swagger-access-public">Public</span>
      : <span className="swagger-access-badge swagger-access-available">Authenticated</span>
  }
  if (!effectiveAccessLoaded) return <span className="swagger-access-badge swagger-access-muted">Checking access</span>
  if (effectiveAccessError) return <span className="swagger-access-badge swagger-access-muted">Access unavailable</span>
  const visible = visibility.operations.some(operation => allowedOperations.has(operation))
  return visible
    ? <span className="swagger-access-badge swagger-access-available">My access</span>
    : <span className="swagger-access-badge swagger-access-restricted">Not in my access</span>
}
