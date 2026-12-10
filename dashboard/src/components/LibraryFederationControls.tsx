import LibraryToolbar from './ux/LibraryToolbar'
import { type ReactNode } from 'react'
import { LibraryKind, LibrarySourceFilter } from '../types/library'
import { libraryStatusTone } from './libraryFederationUtils'
import { LIBRARY_SOURCE_OPTIONS, type UseLibraryFederationResult } from './useLibraryFederation'

function sourceDescription(kind: LibraryKind) {
  if (kind === 'result') return 'Move completed result archives between this controller and a remote team library.'
  if (kind === 'scenario') return 'Pull or promote reusable scenario definitions and referenced scripts between local and remote workspaces.'
  return 'Pull or promote authored scripts between local storage and remote workspaces.'
}

function remoteStatusLabel(status?: string) {
  return status || 'Not connected'
}

function credentialsLabel(ready: boolean) {
  return ready ? 'Credentials ready' : 'Credentials missing'
}

type LibraryFederationControlsProps = {
  kind: LibraryKind
  federation: UseLibraryFederationResult
  projectName?: string
  filtersActive?: boolean
  onResetFilters?: () => void
  searchControl?: ReactNode
  primaryAction?: ReactNode
  filterControls?: ReactNode
  /** How many filters are set; given, the filters fold behind a Filters toggle. */
  filterCount?: number
  onConfigureRemotes?: () => void
  summaryText?: string
  titleHelp?: ReactNode
  headerAccessory?: ReactNode
  headingLevel?: 'h2' | 'h3'
}

export default function LibraryFederationControls({
  kind,
  federation,
  projectName,
  filtersActive,
  onResetFilters,
  searchControl,
  primaryAction,
  filterControls,
  filterCount,
  onConfigureRemotes,
  summaryText,
  titleHelp,
  headerAccessory,
  headingLevel = 'h3',
}: LibraryFederationControlsProps) {
  const {
    remotes,
    selectedRemoteId,
    setSelectedRemoteId,
    sourceFilter,
    setSourceFilter,
    projectMapping,
    includeDependencies,
    setIncludeDependencies,
    loading,
    actionMessage,
    actionError,
    diffMessage,
    selectedRemote,
    credentialsReady,
    actionBlockedReason,
    refreshCatalogs,
  } = federation
  const generalBlockedReason = sourceFilter === 'host' && selectedRemoteId ? actionBlockedReason : ''
  const SectionHeading = headingLevel
  const showRemoteSummary = sourceFilter === 'host' && Boolean(selectedRemoteId)

  return (
    <div className="library-source-controls">
      <div className="library-source-header">
        <div>
          {titleHelp ? (
            <div className="field-label-with-help">
              <SectionHeading className="section-title">{kind === 'result' ? 'Result runs' : kind === 'script' ? 'Script assets' : 'Saved scenarios'}</SectionHeading>
              {titleHelp}
            </div>
          ) : (
            <SectionHeading className="section-title">{kind === 'result' ? 'Result runs' : kind === 'script' ? 'Script assets' : 'Saved scenarios'}</SectionHeading>
          )}
          <p className="library-toolbar-subtitle">{summaryText || sourceDescription(kind)}</p>
        </div>
        {(headerAccessory || showRemoteSummary) && (
          <div className="library-source-summary">
            {headerAccessory}
            {showRemoteSummary && (
              <>
                {onConfigureRemotes ? (
                  <button
                    type="button"
                    className={`script-health-token library-source-pill-link ${libraryStatusTone(selectedRemote?.status)}`}
                    onClick={onConfigureRemotes}
                    title="Manage remote workspaces in Settings > Integrations"
                  >{remoteStatusLabel(selectedRemote?.status)}</button>
                ) : (
                  <span className={`script-health-token ${libraryStatusTone(selectedRemote?.status)}`}>{remoteStatusLabel(selectedRemote?.status)}</span>
                )}
                {onConfigureRemotes ? (
                  <button
                    type="button"
                    className={`script-health-token library-source-pill-link ${credentialsReady ? 'healthy' : 'danger'}`}
                    onClick={onConfigureRemotes}
                    title="Configure remote credentials in Settings > Integrations"
                  >{credentialsLabel(credentialsReady)}</button>
                ) : (
                  <span className={`script-health-token ${credentialsReady ? 'healthy' : 'danger'}`}>{credentialsLabel(credentialsReady)}</span>
                )}
              </>
            )}
          </div>
        )}
      </div>

      <LibraryToolbar filtersActive={filtersActive} filterCount={filterCount} search={searchControl} filters={filterControls} actions={<>{primaryAction}{filtersActive && onResetFilters && <button className="btn btn-secondary" type="button" onClick={onResetFilters}>Reset filters</button>}<button className="btn btn-secondary" type="button" onClick={() => void refreshCatalogs()} disabled={loading}>Refresh</button></>}>
        {sourceFilter === 'host' && !selectedRemoteId && <div><span>Not connected</span>{onConfigureRemotes && <button className="btn btn-secondary" type="button" onClick={onConfigureRemotes}>Connect remote workspace</button>}</div>}
        {sourceFilter === 'host' && <label className="project-redaction-rule-field">
          <span>Remote</span>
          <select className="settings-input library-source-select" value={selectedRemoteId} onChange={event => setSelectedRemoteId(event.target.value)}>
            {remotes.length === 0 && <option value="">No remote configured</option>}
            {remotes.map(remote => (
              <option key={remote.id} value={remote.id}>{remote.name}</option>
            ))}
          </select>
        </label>}
        <label className="project-redaction-rule-field" data-help-topic="source-filter">
          <span>Source</span>
          <select className="settings-input library-source-select" value={sourceFilter} onChange={event => setSourceFilter(event.target.value as LibrarySourceFilter)}>
            {LIBRARY_SOURCE_OPTIONS.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </select>
        </label>
        {sourceFilter === 'host' && <label className="project-redaction-rule-field">
          <span>Project mapping</span>
          <input
            className="settings-input"
            value={projectName?.trim() || projectMapping}
            readOnly
            title={projectMapping ? `Project ID: ${projectMapping}` : undefined}
            placeholder="No project selected"
          />
        </label>}
        {sourceFilter === 'host' && kind === 'scenario' && (
          <label className="library-federation-checkbox">
            <input type="checkbox" checked={includeDependencies} onChange={event => setIncludeDependencies(event.target.checked)} />
            <span>Include referenced scripts</span>
          </label>
        )}
      </LibraryToolbar>

      {generalBlockedReason && <p className="settings-notice">{generalBlockedReason}</p>}
      {actionMessage && <p className="settings-notice" role="status">{actionMessage}</p>}
      {diffMessage && <p className="settings-notice">{diffMessage}</p>}
      {actionError && <p className="settings-error-inline" role="alert">{actionError}</p>}
    </div>
  )
}
