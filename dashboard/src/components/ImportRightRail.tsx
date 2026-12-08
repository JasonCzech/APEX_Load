import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { formatImportLimitBytes, IMPORT_MAX_FILE_BYTES } from '../utils/importSizeLimits'
import LazyLoadBoundary from './LazyLoadBoundary'
import PanelToggle from './ux/PanelToggle'
import TabList from './ux/TabList'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import type { DslCursorContext } from './dslCursorContext'
import type { ScriptDefinition } from '../types/scripts'
import {
  type ImportCoverageData,
  type ImportReviewedHelpSurface,
  type ImportReviewRailData,
  type ImportReviewRailStore,
  type ImportRightRailTab,
  useImportReviewRailData,
} from './importRightRailState'
import ImportCoveragePanel from './ImportCoveragePanel'
import { resolveImportGuide } from './importGuides'
import { IMPORT_REVIEW_TAB_GUIDES, resolveImportFieldHelpTopic } from './importFieldHelpCatalog'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import './SettingsRightRail.css'
import './ImportRightRail.css'

const ScriptContextualHelpPanel = lazy(() => import('./ScriptContextualHelpPanel'))
const ImportReviewRailPanel = lazy(() => import('./ImportReviewRailPanel'))

export type { ImportReviewedHelpSurface, ImportRightRailTab }

export interface ImportRightRailProps {
  sourceKey: string
  collapsed: boolean
  onToggleCollapsed: () => void
  activeTab: ImportRightRailTab
  onSelectTab: (tab: ImportRightRailTab) => void
  reviewedScript?: ScriptDefinition | null
  reviewedSurface?: ImportReviewedHelpSurface
  coverage?: ImportCoverageData | null
  reviewRail?: ImportReviewRailData | null
  reviewRailStore?: ImportReviewRailStore | null
}

export default function ImportRightRail({
  sourceKey,
  collapsed,
  onToggleCollapsed,
  activeTab,
  onSelectTab,
  reviewedScript = null,
  reviewedSurface = 'imported-metadata',
  coverage = null,
  reviewRail: reviewRailProp,
  reviewRailStore = null,
}: ImportRightRailProps) {
  const storeReviewRail = useImportReviewRailData(reviewRailStore)
  const reviewRail = reviewRailProp !== undefined ? reviewRailProp : storeReviewRail
  const reviewActive = Boolean(reviewRail?.active)
  const prevReviewActiveRef = useRef(reviewActive)

  const asideRef = useRef<HTMLElement | null>(null)
  const [focusedConfigPath, setFocusedConfigPath] = useState<string | null>(null)
  const [focusedTopicKey, setFocusedTopicKey] = useState<string | null>(null)
  const viewportMaxHeightRef = useViewportMaxHeight({
    maxHeightProperty: '--settings-right-rail-max-height',
    minWidthPx: 1321,
  })
  const setAsideRef = useCallback((node: HTMLElement | null) => {
    asideRef.current = node
    viewportMaxHeightRef(node)
  }, [viewportMaxHeightRef])
  const guide = resolveImportGuide(sourceKey)
  const maxLimitLabel = formatImportLimitBytes(IMPORT_MAX_FILE_BYTES[guide.sizeKind])

  useEffect(() => {
    const wasActive = prevReviewActiveRef.current
    prevReviewActiveRef.current = reviewActive
    if (!wasActive && reviewActive) {
      onSelectTab('review')
    } else if (wasActive && !reviewActive && activeTab === 'review') {
      onSelectTab('help')
    }
  }, [activeTab, onSelectTab, reviewActive])

  const effectiveTab: ImportRightRailTab = !reviewActive && activeTab === 'review' ? 'help' : activeTab

  useEffect(() => {
    setFocusedConfigPath(null)
    setFocusedTopicKey(null)
  }, [sourceKey, reviewedScript])

  useEffect(() => {
    if (collapsed) return
    const host = asideRef.current?.closest('.scripts-import-layout')
    if (!host) return
    const handleInteraction = (event: Event) => {
      const target = event.target
      if (!(target instanceof Element)) return
      if (target.closest('#scripts-import-right-rail')) return
      const dslHolder = target.closest<HTMLElement>('[data-dsl-field]')
      const rawField = dslHolder?.dataset.dslField?.trim()
      if (rawField && rawField.startsWith('config.')) {
        setFocusedTopicKey(null)
        setFocusedConfigPath(rawField)
        return
      }
      const topicHolder = target.closest<HTMLElement>('[data-help-topic]')
      const topicKey = topicHolder?.dataset.helpTopic?.trim()
      if (topicKey) {
        setFocusedConfigPath(null)
        setFocusedTopicKey(topicKey)
      }
    }
    host.addEventListener('focusin', handleInteraction)
    host.addEventListener('click', handleInteraction)
    return () => {
      host.removeEventListener('focusin', handleInteraction)
      host.removeEventListener('click', handleInteraction)
    }
  }, [collapsed, sourceKey])

  const focusedTopic = useMemo(
    () => resolveImportFieldHelpTopic(focusedTopicKey),
    [focusedTopicKey],
  )

  const focusedDslCursorContext = useMemo<DslCursorContext | null>(() => {
    if (!focusedConfigPath) return null
    const segments = focusedConfigPath.replace(/^config\./, '').split('.').filter(Boolean)
    return {
      jsonPath: ['config', ...segments],
      propertyKey: segments[segments.length - 1] ?? null,
      stringValue: null,
      templateToken: null,
      scope: 'config',
      configPath: focusedConfigPath,
      actionTypeHint: null,
      actionFieldPath: null,
      contextKey: focusedConfigPath,
    }
  }, [focusedConfigPath])

  const activeTabGuide = reviewActive
    ? IMPORT_REVIEW_TAB_GUIDES[reviewRail?.activeReviewTab ?? 'review']
    : null

  const docHref = preserveWorkspaceScopeHref(
    sourceKey === 'enterprise_archive' ? '#/docs?guide=user-guide&article=lr-web' : '#/docs?guide=user-guide&article=imports',
    typeof window !== 'undefined' ? window.location.hash : '',
  )
  const secretsHref = preserveWorkspaceScopeHref(
    '#/shared-assets?section=secrets',
    typeof window !== 'undefined' ? window.location.hash : '',
  )
  const docLabel = sourceKey === 'enterprise_archive' ? 'LoadRunner import guide' : 'Script authoring & import guide'

  if (collapsed) {
    return (
      <PanelToggle
        id="scripts-import-right-rail-restore"
        className="ux-panel-rail settings-right-rail-restore import-right-rail-restore"
        side="end"
        expanded={false}
        iconOnly={false}
        panelName="Import companion"
        collapsedLabel={reviewActive ? 'Review' : 'Help'}
        controls="scripts-import-right-rail"
        onToggle={onToggleCollapsed}
      />
    )
  }

  return (
    <aside
      ref={setAsideRef}
      id="scripts-import-right-rail"
      className="ux-panel-rail settings-right-rail import-right-rail"
      aria-label="Import companion"
    >
      <div className="settings-right-rail-header">
        <TabList
          className="settings-right-rail-tabs ux-underline-tabs"
          aria-label="Import companion sections"
        >
          {reviewActive && (
            <button
              id="import-right-rail-tab-review"
              type="button"
              role="tab"
              className="settings-right-rail-tab ux-underline-tab"
              aria-selected={effectiveTab === 'review'}
              aria-controls="import-right-rail-panel-review"
              tabIndex={effectiveTab === 'review' ? 0 : -1}
              onClick={() => onSelectTab('review')}
            >
              Review &amp; save
            </button>
          )}
          <button
            id="import-right-rail-tab-help"
            type="button"
            role="tab"
            className="settings-right-rail-tab ux-underline-tab"
            aria-selected={effectiveTab === 'help'}
            aria-controls="import-right-rail-panel-help"
            tabIndex={effectiveTab === 'help' ? 0 : -1}
            onClick={() => onSelectTab('help')}
          >
            Help
          </button>
          <button
            id="import-right-rail-tab-coverage"
            type="button"
            role="tab"
            className="settings-right-rail-tab ux-underline-tab"
            aria-selected={effectiveTab === 'coverage'}
            aria-controls="import-right-rail-panel-coverage"
            tabIndex={effectiveTab === 'coverage' ? 0 : -1}
            onClick={() => onSelectTab('coverage')}
          >
            Import coverage
          </button>
        </TabList>
        <PanelToggle
          side="end"
          expanded
          panelName="Import companion"
          controls="scripts-import-right-rail"
          onToggle={onToggleCollapsed}
        />
      </div>

      {reviewActive && reviewRail && (
        <section
          id="import-right-rail-panel-review"
          role="tabpanel"
          aria-labelledby="import-right-rail-tab-review"
          hidden={effectiveTab !== 'review'}
        >
          <LazyLoadBoundary title="The import review summary panel could not be loaded.">
            <Suspense fallback={<div className="settings-right-rail-panel-body" />}>
              <ImportReviewRailPanel data={reviewRail} />
            </Suspense>
          </LazyLoadBoundary>
        </section>
      )}

      <section
        id="import-right-rail-panel-help"
        role="tabpanel"
        aria-labelledby="import-right-rail-tab-help"
        hidden={effectiveTab !== 'help'}
      >
        <div className="settings-right-rail-panel-body">
          {focusedTopic ? (
            <article className="settings-companion-card" data-testid="import-field-help">
              <header className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  {focusedTopic.eyebrow && <h3 className="settings-companion-eyebrow">{focusedTopic.eyebrow}</h3>}
                  <strong>{focusedTopic.title}</strong>
                </div>
                <button
                  type="button"
                  className="btn btn-sm btn-ghost"
                  data-testid="import-help-reset"
                  onClick={() => setFocusedTopicKey(null)}
                >
                  Show overview guide
                </button>
              </header>
              <p>{focusedTopic.summary}</p>
              {focusedTopic.points && focusedTopic.points.length > 0 && (
                <ul className="import-right-rail-list">
                  {focusedTopic.points.map(point => <li key={point}>{point}</li>)}
                </ul>
              )}
              <div className="settings-help-subsection">
                <h4>Documentation</h4>
                <div className="settings-companion-links">
                  <a className="related-link" href={docHref}>{docLabel}</a>
                  <a className="related-link" href={secretsHref}>Shared assets → Secrets</a>
                </div>
              </div>
            </article>
          ) : !focusedDslCursorContext && activeTabGuide ? (
            <>
              <article className="settings-companion-card" data-testid="import-tab-help">
                <header className="settings-companion-card-header">
                  <div className="settings-companion-card-heading">
                    {activeTabGuide.eyebrow && <h3 className="settings-companion-eyebrow">{activeTabGuide.eyebrow}</h3>}
                    <strong>{activeTabGuide.title}</strong>
                  </div>
                </header>
                <p>{activeTabGuide.summary}</p>
                {activeTabGuide.points && activeTabGuide.points.length > 0 && (
                  <ul className="import-right-rail-list">
                    {activeTabGuide.points.map(point => <li key={point}>{point}</li>)}
                  </ul>
                )}
                <div className="settings-help-subsection">
                  <h4>Documentation</h4>
                  <div className="settings-companion-links">
                    <a className="related-link" href={docHref}>{docLabel}</a>
                    <a className="related-link" href={secretsHref}>Shared assets → Secrets</a>
                  </div>
                </div>
              </article>

              <details className="import-coverage-rail-subgroup import-rail-overview-disclosure">
                <summary>
                  <span className="import-coverage-rail-summary-label">Importer overview &amp; upload workflow</span>
                </summary>
                <div className="import-coverage-rail-subgroup-body">
                  <p className="import-coverage-rail-hint">{guide.expectedSource}</p>
                  <h4>Workflow</h4>
                  <ol className="import-right-rail-list">
                    {guide.steps.map(step => <li key={step}>{step}</li>)}
                  </ol>
                  <h4>Watch out for</h4>
                  <ul className="import-right-rail-list">
                    {guide.pitfalls.map(pitfall => <li key={pitfall}>{pitfall}</li>)}
                  </ul>
                </div>
              </details>
            </>
          ) : !focusedDslCursorContext && (
            <article className="settings-companion-card">
              <header className="settings-companion-card-header">
                <div className="settings-companion-card-heading">
                  <h3 className="settings-companion-eyebrow">Active importer</h3>
                  <strong>{guide.title}</strong>
                </div>
              </header>
              <p>{guide.expectedSource}</p>
              <h4>Workflow</h4>
              <ol className="import-right-rail-list">
                {guide.steps.map(step => <li key={step}>{step}</li>)}
              </ol>
              <h4>Watch out for</h4>
              <ul className="import-right-rail-list">
                {guide.pitfalls.map(pitfall => <li key={pitfall}>{pitfall}</li>)}
              </ul>
              <div className="settings-help-subsection">
                <h4>Documentation</h4>
                <div className="settings-companion-links">
                  <a className="related-link" href={docHref}>{docLabel}</a>
                  <a className="related-link" href={secretsHref}>Shared assets → Secrets</a>
                </div>
              </div>
            </article>
          )}

          {!focusedTopic && (focusedDslCursorContext || (!reviewActive && reviewedScript)) && (
            <LazyLoadBoundary title="The import contextual help panel could not be loaded.">
              <Suspense fallback={null}>
                <ScriptContextualHelpPanel
                  surface={focusedDslCursorContext ? 'source' : reviewedSurface}
                  script={reviewedScript ?? { protocol: 'http', actions: [] }}
                  dslCursorContext={focusedDslCursorContext}
                  onClearFieldSelection={focusedDslCursorContext ? () => setFocusedConfigPath(null) : undefined}
                />
              </Suspense>
            </LazyLoadBoundary>
          )}
        </div>
      </section>

      <section
        id="import-right-rail-panel-coverage"
        role="tabpanel"
        aria-labelledby="import-right-rail-tab-coverage"
        hidden={effectiveTab !== 'coverage'}
      >
        <ImportCoveragePanel
          guide={guide}
          maxLimitLabel={maxLimitLabel}
          coverage={coverage}
        />
      </section>
    </aside>
  )
}
