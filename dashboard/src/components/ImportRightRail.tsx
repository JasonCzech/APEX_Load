import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { formatImportLimitBytes, IMPORT_MAX_FILE_BYTES } from '../utils/importSizeLimits'
import LazyLoadBoundary from './LazyLoadBoundary'
import PanelToggle from './ux/PanelToggle'
import TabList from './ux/TabList'
import { useViewportMaxHeight } from './ux/useSectionListKeys'
import type { DslCursorContext } from './dslCursorContext'
import type { ScriptDefinition } from '../types/scripts'
import type { ImportReviewedHelpSurface, ImportRightRailTab } from './importRightRailState'
import { resolveImportGuide } from './importGuides'
import { resolveImportFieldHelpTopic } from './importFieldHelpCatalog'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import './SettingsRightRail.css'
import './ImportRightRail.css'

const ScriptContextualHelpPanel = lazy(() => import('./ScriptContextualHelpPanel'))

export type { ImportReviewedHelpSurface, ImportRightRailTab }

export interface ImportRightRailProps {
  sourceKey: string
  collapsed: boolean
  onToggleCollapsed: () => void
  activeTab: ImportRightRailTab
  onSelectTab: (tab: ImportRightRailTab) => void
  reviewedScript?: ScriptDefinition | null
  reviewedSurface?: ImportReviewedHelpSurface
}

export default function ImportRightRail({
  sourceKey,
  collapsed,
  onToggleCollapsed,
  activeTab,
  onSelectTab,
  reviewedScript = null,
  reviewedSurface = 'imported-metadata',
}: ImportRightRailProps) {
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

  if (collapsed) {
    return (
      <PanelToggle
        id="scripts-import-right-rail-restore"
        className="ux-panel-rail settings-right-rail-restore import-right-rail-restore"
        side="end"
        expanded={false}
        iconOnly={false}
        panelName="Import companion"
        collapsedLabel="Help"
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
          <button
            id="import-right-rail-tab-help"
            type="button"
            role="tab"
            className="settings-right-rail-tab ux-underline-tab"
            aria-selected={activeTab === 'help'}
            aria-controls="import-right-rail-panel-help"
            tabIndex={activeTab === 'help' ? 0 : -1}
            onClick={() => onSelectTab('help')}
          >
            Help
          </button>
          <button
            id="import-right-rail-tab-coverage"
            type="button"
            role="tab"
            className="settings-right-rail-tab ux-underline-tab"
            aria-selected={activeTab === 'coverage'}
            aria-controls="import-right-rail-panel-coverage"
            tabIndex={activeTab === 'coverage' ? 0 : -1}
            onClick={() => onSelectTab('coverage')}
          >
            Coverage &amp; limits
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

      <section
        id="import-right-rail-panel-help"
        role="tabpanel"
        aria-labelledby="import-right-rail-tab-help"
        hidden={activeTab !== 'help'}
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
                  <a className="related-link" href={preserveWorkspaceScopeHref(sourceKey === 'enterprise_archive' ? '#/docs?guide=user-guide&article=lr-web' : '#/docs?guide=user-guide&article=imports', typeof window !== 'undefined' ? window.location.hash : '')}>
                    {sourceKey === 'enterprise_archive' ? 'LoadRunner import guide' : 'Script authoring & import guide'}
                  </a>
                  <a className="related-link" href={preserveWorkspaceScopeHref('#/shared-assets?section=secrets', typeof window !== 'undefined' ? window.location.hash : '')}>
                    Shared assets → Secrets
                  </a>
                </div>
              </div>
            </article>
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
                  <a className="related-link" href={preserveWorkspaceScopeHref(sourceKey === 'enterprise_archive' ? '#/docs?guide=user-guide&article=lr-web' : '#/docs?guide=user-guide&article=imports', typeof window !== 'undefined' ? window.location.hash : '')}>
                    {sourceKey === 'enterprise_archive' ? 'LoadRunner import guide' : 'Script authoring & import guide'}
                  </a>
                  <a className="related-link" href={preserveWorkspaceScopeHref('#/shared-assets?section=secrets', typeof window !== 'undefined' ? window.location.hash : '')}>
                    Shared assets → Secrets
                  </a>
                </div>
              </div>
            </article>
          )}

          {!focusedTopic && (reviewedScript || focusedDslCursorContext) && (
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
        hidden={activeTab !== 'coverage'}
      >
        <div className="settings-right-rail-panel-body">
          <article className="settings-companion-card">
            <header className="settings-companion-card-header">
              <div className="settings-companion-card-heading">
                <h3 className="settings-companion-eyebrow">Limits &amp; compatibility</h3>
                <strong>{guide.title}</strong>
              </div>
            </header>
            <dl className="import-right-rail-facts">
              <div><dt>Max upload</dt><dd>{maxLimitLabel}</dd></div>
              <div><dt>Accepted</dt><dd>{guide.extensions}</dd></div>
              <div><dt>Targets</dt><dd>{guide.targetProtocols}</dd></div>
            </dl>
            <h4>Coverage notes</h4>
            <ul className="import-right-rail-list">
              {guide.coverageNotes.map(note => <li key={note}>{note}</li>)}
            </ul>
          </article>
        </div>
      </section>
    </aside>
  )
}
