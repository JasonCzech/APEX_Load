import { useEffect, useId, useMemo, useState, type ReactNode } from 'react'
import { helpAreaLabel } from './helpRouteKey'
import { helpArticleHash, type HelpArticle } from '../helpContent'
import { readStoredString, writeStoredString } from '../utils/browserStorage'
import type { GuideHeading, GuideOutlineEntry } from './helpArticleOutline'
import {
  getRelatedAppLinks,
  getSiblingArticles,
  HELP_RIGHT_RAIL_TAB_KEY,
} from './helpRightRailModel'
import { markdownPlainText } from './repositoryGuideMarkdown'
import { MarkdownLabel } from './MarkdownRenderer'
import EmptyState from './ux/EmptyState'
import PanelToggle from './ux/PanelToggle'
import TabList from './ux/TabList'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import './SettingsRightRail.css'

export type HelpRightRailTab = 'primary' | 'context'

export type HelpRightRailMode =
  | {
      kind: 'article'
      article: HelpArticle
      headings: GuideHeading[]
      outline: GuideOutlineEntry[]
      sectioned: boolean
      activeSection?: string
      sectionHref: (id: string) => string
      onCopyLink: () => void
      copyStatus: string
      isAdmin: boolean
      canOpenSettings?: boolean
      canManageSystem?: boolean
      canAccessSecurityPolicies?: boolean
      canUseAccessWorkspace?: boolean
      currentHash: string
      quickActionSlot?: ReactNode
    }
  | {
      kind: 'swagger'
      title: string
      version: string
      serverUrl: string
      totalOperations: number
      filteredCount: number
      categories: { name: string; count: number; totalCount: number }[]
      selectedCategory: string
      onSelectCategory: (category: string) => void
      onDownloadOpenApi: () => void
      downloadDisabled?: boolean
      downloadStatus: string
      accessSummary: { accessible: number; total: number; loaded: boolean; error: boolean }
    }

export interface HelpRightRailProps {
  collapsed: boolean
  onToggleCollapsed: () => void
  isDesktopWide: boolean
  mode: HelpRightRailMode
}

function readStoredHelpRailTab(): HelpRightRailTab {
  return readStoredString(HELP_RIGHT_RAIL_TAB_KEY) === 'context' ? 'context' : 'primary'
}

export default function HelpRightRail({ collapsed, onToggleCollapsed, isDesktopWide, mode }: HelpRightRailProps) {
  const [activeTab, setActiveTab] = useState<HelpRightRailTab>(readStoredHelpRailTab)
  const [sectionFilter, setSectionFilter] = useState('')
  const [spySection, setSpySection] = useState<string | undefined>(undefined)

  const baseId = useId()
  const railId = `${baseId}-help-rail`
  const primaryTabId = `${baseId}-tab-primary`
  const contextTabId = `${baseId}-tab-context`
  const sectionFilterId = `${baseId}-section-filter`

  const viewportRef = useViewportMaxHeight({
    maxHeightProperty: '--settings-right-rail-max-height',
    minWidthPx: 1321,
  })

  const selectTab = (tab: HelpRightRailTab) => {
    setActiveTab(tab)
    writeStoredString(HELP_RIGHT_RAIL_TAB_KEY, tab)
  }

  const articleKey = mode.kind === 'article' ? mode.article.id : 'swagger'
  const urlSection = mode.kind === 'article' ? mode.activeSection : undefined
  const showOutlineTab = mode.kind === 'article' ? isDesktopWide && !collapsed && mode.headings.length > 1 : true
  const effectiveTab: HelpRightRailTab = showOutlineTab ? activeTab : 'context'

  useEffect(() => {
    setSectionFilter('')
    setSpySection(urlSection)
  }, [articleKey, urlSection])

  const articleHeadings = mode.kind === 'article' ? mode.headings : null
  const outlineHeadingIds = useMemo(
    () => (articleHeadings && showOutlineTab ? articleHeadings.map(heading => heading.id) : []),
    [articleHeadings, showOutlineTab],
  )

  useEffect(() => {
    if (mode.kind !== 'article' || !showOutlineTab || effectiveTab !== 'primary') return
    if (typeof IntersectionObserver === 'undefined' || outlineHeadingIds.length === 0) return

    const scroller = document.querySelector<HTMLElement>('.main-content')
    const visibleIds = new Set<string>()
    const targets = outlineHeadingIds
      .map(id => document.getElementById(id))
      .filter((el): el is HTMLElement => el !== null)
    if (targets.length === 0) return

    const observer = new IntersectionObserver(
      entries => {
        for (const entry of entries) {
          if (entry.isIntersecting) visibleIds.add(entry.target.id)
          else visibleIds.delete(entry.target.id)
        }
        if (visibleIds.size > 0) {
          const firstVisible = outlineHeadingIds.find(id => visibleIds.has(id))
          if (firstVisible) setSpySection(firstVisible)
        }
      },
      { root: scroller, rootMargin: '-88px 0px -65% 0px', threshold: [0, 1] },
    )
    for (const target of targets) observer.observe(target)
    return () => observer.disconnect()
  }, [effectiveTab, mode.kind, outlineHeadingIds, showOutlineTab])

  const articleMode = mode.kind === 'article' ? mode : null
  const swaggerMode = mode.kind === 'swagger' ? mode : null

  const filteredHeadings = useMemo(() => {
    if (!articleMode) return []
    const needle = sectionFilter.trim().toLowerCase()
    if (!needle) return articleMode.headings
    return articleMode.headings.filter(heading => markdownPlainText(heading.text).toLowerCase().includes(needle))
  }, [articleMode, sectionFilter])

  const relatedLinks = useMemo(
    () => (articleMode
      ? getRelatedAppLinks(articleMode.article.id, articleMode.isAdmin, articleMode.currentHash, {
          canOpenSettings: articleMode.canOpenSettings,
          canManageSystem: articleMode.canManageSystem,
          canAccessSecurityPolicies: articleMode.canAccessSecurityPolicies,
          canUseAccessWorkspace: articleMode.canUseAccessWorkspace,
        })
      : []),
    [articleMode],
  )
  const siblingArticles = useMemo(
    () => (articleMode ? getSiblingArticles(articleMode.article, articleMode.isAdmin) : []),
    [articleMode],
  )
  const articleOutline = articleMode?.outline ?? null
  const articleSectioned = articleMode?.sectioned ?? false
  const parentSectionById = useMemo(() => {
    const map = new Map<string, string>()
    if (!articleSectioned || !articleOutline) return map
    for (const entry of articleOutline) {
      map.set(entry.heading.id, entry.heading.id)
      for (const child of entry.children) {
        map.set(child.id, entry.heading.id)
      }
    }
    return map
  }, [articleOutline, articleSectioned])

  if (collapsed) {
    return (
      <PanelToggle
        className="settings-right-rail-restore ux-panel-rail"
        side="end"
        expanded={false}
        panelName="help companion panel"
        collapsedLabel="Help tools"
        controls={railId}
        onToggle={onToggleCollapsed}
      />
    )
  }

  const primaryLabel = swaggerMode ? 'Categories' : 'On this page'
  const contextLabel = swaggerMode ? 'API guide' : 'Context & tools'
  const rawOutlineSection = articleMode ? (spySection || articleMode.activeSection) : undefined
  const currentOutlineSection = articleMode && rawOutlineSection && articleMode.sectioned && !sectionFilter.trim()
    ? (parentSectionById.get(rawOutlineSection) ?? rawOutlineSection)
    : rawOutlineSection

  const scrollToTop = () => {
    const scroller = document.querySelector<HTMLElement>('.main-content')
    const reduced = typeof window !== 'undefined' && window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    const behavior = reduced ? 'instant' : 'smooth'
    if (scroller?.scrollTo) scroller.scrollTo({ top: 0, behavior })
    else window.scrollTo?.({ top: 0, behavior })
  }

  return (
    <aside
      ref={viewportRef}
      id={railId}
      className="settings-right-rail help-right-rail"
      aria-label="Help companion"
      data-testid="help-right-rail"
    >
      <div className="settings-right-rail-header">
        {showOutlineTab ? (
          <TabList className="settings-right-rail-tabs" aria-label="Help companion views">
            <button
              id={primaryTabId}
              type="button"
              role="tab"
              aria-selected={effectiveTab === 'primary'}
              tabIndex={effectiveTab === 'primary' ? 0 : -1}
              className="settings-right-rail-tab"
              onClick={() => selectTab('primary')}
            >
              <span>{primaryLabel}</span>
              <span className="settings-right-rail-count">
                {swaggerMode ? swaggerMode.categories.length : articleMode!.headings.length}
              </span>
            </button>
            <button
              id={contextTabId}
              type="button"
              role="tab"
              aria-selected={effectiveTab === 'context'}
              tabIndex={effectiveTab === 'context' ? 0 : -1}
              className="settings-right-rail-tab"
              onClick={() => selectTab('context')}
            >
              {contextLabel}
            </button>
          </TabList>
        ) : (
          <span className="help-right-rail-title">{contextLabel}</span>
        )}
        <PanelToggle
          side="end"
          expanded={true}
          panelName="help companion panel"
          controls={railId}
          onToggle={onToggleCollapsed}
        />
      </div>

      {articleMode && effectiveTab === 'primary' && showOutlineTab && (
        <div
          className="settings-right-rail-panel-body"
          role="tabpanel"
          aria-labelledby={primaryTabId}
        >
          <div className="settings-companion-card">
            {articleMode.headings.length > 15 && (
              <div className="help-rail-filter">
                <label htmlFor={sectionFilterId}>Filter sections</label>
                <div className="help-rail-filter-row">
                  <input
                    id={sectionFilterId}
                    type="search"
                    autoComplete="off"
                    value={sectionFilter}
                    onChange={event => setSectionFilter(event.target.value)}
                    placeholder="Filter sections…"
                  />
                  {sectionFilter && (
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => setSectionFilter('')}
                    >
                      Clear filter
                    </button>
                  )}
                </div>
              </div>
            )}
            <nav className="help-rail-toc" aria-label="On this page">
              {sectionFilter.trim() ? (
                filteredHeadings.length > 0 ? (
                  <ul>
                    {filteredHeadings.map(heading => (
                      <li key={heading.id} className={heading.level === 3 ? 'help-rail-toc-nested' : undefined}>
                        <a
                          href={articleMode.sectionHref(heading.id)}
                          aria-current={currentOutlineSection === heading.id ? 'location' : undefined}
                        >
                          <MarkdownLabel text={heading.text} />
                        </a>
                      </li>
                    ))}
                  </ul>
                ) : (
                  <EmptyState
                    title="No matching sections"
                    hint="Clear the section filter to view all headings."
                  />
                )
              ) : articleMode.sectioned ? (
                <ul>
                  {articleMode.outline.map(({ heading, children }) => (
                    <li key={heading.id}>
                      <a
                        href={articleMode.sectionHref(heading.id)}
                        aria-current={currentOutlineSection === heading.id ? 'location' : undefined}
                      >
                        <MarkdownLabel text={heading.text} />
                      </a>
                      {children.length > 0 && (
                        <>
                          {' '}
                          <span className="help-toc-count">
                            {children.length}
                            <span className="sr-only"> subsections</span>
                          </span>
                        </>
                      )}
                    </li>
                  ))}
                </ul>
              ) : (
                <ul>
                  {articleMode.headings.map(heading => (
                    <li key={heading.id} className={heading.level === 3 ? 'help-rail-toc-nested' : undefined}>
                      <a
                        href={articleMode.sectionHref(heading.id)}
                        aria-current={currentOutlineSection === heading.id ? 'location' : undefined}
                      >
                        <MarkdownLabel text={heading.text} />
                      </a>
                    </li>
                  ))}
                </ul>
              )}
            </nav>
            <button type="button" className="btn btn-secondary btn-sm" onClick={scrollToTop}>
              Back to top
            </button>
          </div>
        </div>
      )}

      {articleMode && effectiveTab === 'context' && (
        <div
          className="settings-right-rail-panel-body"
          role={showOutlineTab ? 'tabpanel' : undefined}
          aria-labelledby={showOutlineTab ? contextTabId : undefined}
        >
          <div className="settings-companion-card">
            <div className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Article details</h3>
                <strong>{articleMode.article.title}</strong>
              </div>
              <span className="settings-companion-chip">{helpAreaLabel(articleMode.article.area)}</span>
            </div>
            <dl className="settings-help-kv">
              <div>
                <dt>Group</dt>
                <dd>{articleMode.article.group || helpAreaLabel(articleMode.article.area)}</dd>
              </div>
              <div>
                <dt>Owner</dt>
                <dd>{articleMode.article.owner}</dd>
              </div>
              <div>
                <dt>Source</dt>
                <dd className="settings-help-path">{articleMode.article.path}</dd>
              </div>
            </dl>
            <div className="help-rail-actions">
              <button type="button" className="btn btn-secondary btn-sm" onClick={articleMode.onCopyLink}>
                Copy article link
              </button>
              <span className="help-rail-status" role="status">{articleMode.copyStatus}</span>
            </div>
            {articleMode.quickActionSlot}
          </div>

          {relatedLinks.length > 0 && (
            <div className="settings-companion-card">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Related in APEX Load</h3>
              </div>
              <ul className="help-rail-link-list">
                {relatedLinks.map(link => (
                  <li key={`${link.href}:${link.label}`}>
                    <a href={link.href}>{link.label}</a>
                    <p>{link.description}</p>
                  </li>
                ))}
              </ul>
            </div>
          )}

          {siblingArticles.length > 0 && (
            <div className="settings-companion-card">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">More in this group</h3>
              </div>
              <ul className="help-rail-link-list">
                {siblingArticles.map(sibling => (
                  <li key={sibling.id}>
                    <a href={helpArticleHash(sibling)}>{sibling.title}</a>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}

      {swaggerMode && effectiveTab === 'primary' && (
        <div
          className="settings-right-rail-panel-body"
          role="tabpanel"
          aria-labelledby={primaryTabId}
        >
          <div className="settings-companion-card">
            <div className="settings-companion-card-heading">
              <h3 className="settings-companion-eyebrow">Endpoint categories</h3>
            </div>
            <ul className="help-rail-category-list">
              <li>
                <button
                  type="button"
                  className="help-rail-category-btn"
                  aria-pressed={swaggerMode.selectedCategory === 'all'}
                  onClick={() => swaggerMode.onSelectCategory('all')}
                >
                  <span>All categories</span>
                  <span className="settings-right-rail-count">
                    {swaggerMode.filteredCount === swaggerMode.totalOperations
                      ? swaggerMode.totalOperations
                      : `${swaggerMode.filteredCount}/${swaggerMode.totalOperations}`}
                  </span>
                </button>
              </li>
              {swaggerMode.categories.map(category => (
                <li key={category.name}>
                  <button
                    type="button"
                    className="help-rail-category-btn"
                    aria-pressed={swaggerMode.selectedCategory === category.name}
                    onClick={() => swaggerMode.onSelectCategory(category.name)}
                  >
                    <span>{category.name}</span>
                    <span className="settings-right-rail-count">
                      {category.count === category.totalCount
                        ? category.totalCount
                        : `${category.count}/${category.totalCount}`}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          </div>
        </div>
      )}

      {swaggerMode && effectiveTab === 'context' && (
        <div
          className="settings-right-rail-panel-body"
          role="tabpanel"
          aria-labelledby={contextTabId}
        >
          <div className="settings-companion-card">
            <div className="settings-companion-card-heading">
              <h3 className="settings-companion-eyebrow">API guide</h3>
              <strong>{swaggerMode.title}</strong>
            </div>
            <dl className="settings-help-kv">
              <div>
                <dt>Schema version</dt>
                <dd>{swaggerMode.version || '1.0.0'}</dd>
              </div>
              <div>
                <dt>Server base URL</dt>
                <dd className="settings-help-path">{swaggerMode.serverUrl || 'http://localhost:8080'}</dd>
              </div>
              <div>
                <dt>Auth schemes</dt>
                <dd>Bearer, API key, OIDC</dd>
              </div>
              <div>
                <dt>Endpoint coverage</dt>
                <dd>
                  {swaggerMode.accessSummary.error
                    ? 'Access summary unavailable'
                    : !swaggerMode.accessSummary.loaded
                      ? 'Checking access…'
                      : `${swaggerMode.accessSummary.accessible} of ${swaggerMode.accessSummary.total} endpoints in my access`}
                </dd>
              </div>
            </dl>
            <div className="help-rail-actions">
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                disabled={swaggerMode.downloadDisabled}
                onClick={swaggerMode.onDownloadOpenApi}
              >
                Download OpenAPI spec
              </button>
              <span className="help-rail-status" role="status">{swaggerMode.downloadStatus}</span>
            </div>
          </div>

          <div className="settings-companion-card">
            <div className="settings-companion-card-heading">
              <h3 className="settings-companion-eyebrow">Related API guides</h3>
            </div>
            <ul className="help-rail-link-list">
              <li>
                <a href="#/docs?guide=general&article=authentication">API authentication</a>
                <p>Service accounts, tokens, and RBAC operation checks</p>
              </li>
              <li>
                <a href="#/docs?guide=general&article=api-overview">Overview & first API calls</a>
                <p>Interactive base URL and quick-start controller requests</p>
              </li>
              <li>
                <a href="#/docs?guide=general&article=api-workflows">API workflow examples</a>
                <p>End-to-end test execution and reporting curl recipes</p>
              </li>
            </ul>
          </div>
        </div>
      )}
    </aside>
  )
}
