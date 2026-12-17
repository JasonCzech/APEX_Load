import { useEffect, useMemo, useRef } from 'react'
import { useNavigationGuard, type NavigationGuard } from '../hooks/NavigationGuardProvider'
import type { SharedDataPool } from '../types'
import DataPoolCommitDialog from './DataPoolCommitDialog'
import SaveFilteredPoolDialog from './SaveFilteredPoolDialog'
import SettingsConfirmDialog from './SettingsConfirmDialog'
import SharedAssetUsedBy from './SharedAssetUsedBy'
import type { DataPoolsController } from './useDataPoolsController'
import DataRowGrid from './ux/DataRowGrid'
import { gridView } from './ux/dataRowGridModel'
import EmptyState from './ux/EmptyState'
import LoadingState from './ux/LoadingState'
import { groupThousands } from '../utils/numberFormat'
import './parityPanels.css'

// The engine's per-data-source column cap, which the server enforces too.
const DATA_POOL_MAX_COLUMNS = 4096

/** Name and description of a new pool; the page opens it once created. */
export function DataPoolCreateForm({ c, onCreated }: { c: DataPoolsController; onCreated: (pool: SharedDataPool) => void }) {
  const { draft, catalogBusy } = c
  const create = async () => {
    const pool = await c.create()
    if (pool) onCreated(pool)
  }
  return <div className="settings-subsection">
    <div className="settings-manager-summary">
      <div>
        <span className="setting-label">Create a data pool</span>
        <span className="setting-desc">Runs copy the rows when they start. Edit them here, or import a CSV.</span>
      </div>
    </div>
    <div className="inline-create-row" style={{ gridTemplateColumns: 'minmax(0, 1fr) minmax(0, 1fr) auto' }}>
      <input
        className="settings-input"
        value={draft.name}
        disabled={catalogBusy}
        onChange={event => draft.setField('name', event.target.value)}
        placeholder="Data pool name, e.g. Customer Accounts"
        aria-label="Data pool name"
      />
      <input
        className="settings-input"
        value={draft.description}
        disabled={catalogBusy}
        onChange={event => draft.setField('description', event.target.value)}
        placeholder="Optional description"
        aria-label="Data pool description"
      />
      <button className="btn btn-secondary btn-sm" type="button" onClick={() => void create()} disabled={!draft.name.trim() || catalogBusy || !draft.projectId}>
        Create data pool
      </button>
    </div>
    {draft.projectId ? (
      <p className="new-test-inline-note">{`Creates in project "${c.activeProject?.id === draft.projectId ? c.activeProject.name : draft.projectId}".`}</p>
    ) : <p className="new-test-inline-note">Select a project to create data pools.</p>}
  </div>
}

/**
 * The open pool's rows: the grid, CSV import with its preview, export, and
 * row deletes. canManage decides whether anything here can change.
 */
export function DataPoolDetail({ c, canManage }: { c: DataPoolsController; canManage: boolean }) {
  const {
    activeProject, selectedId: selectedDataPoolId, selectedPool: selectedDataPool, poolUses, poolScriptUses,
    rows: dataPoolRows, rowsTotal: dataPoolRowsTotal, rowsHasMore: dataPoolRowsHasMore, rowsNextCursor: dataPoolRowsNextCursor,
    rowsLoadBusy: dataPoolRowsLoadBusy, importDraft: dataPoolImportDraft, importMode: dataPoolImportMode, importBusy: dataPoolImportBusy,
    exportBusy: dataPoolExportBusy, rowDeleteBusy: dataPoolRowDeleteBusy, error: dataPoolActionError,
  } = c
  const hasPendingImportDraft = Boolean(selectedDataPoolId && dataPoolImportDraft && dataPoolImportDraft.poolId === selectedDataPoolId)
  const pendingImportRef = useRef({ hasPendingImportDraft, confirmImport: c.confirmImport, cancelImport: c.cancelImport })
  pendingImportRef.current = { hasPendingImportDraft, confirmImport: c.confirmImport, cancelImport: c.cancelImport }
  const importDraftGuard = useMemo<NavigationGuard>(() => ({
    id: `data-pool-import-draft-${selectedDataPoolId || 'none'}`,
    label: 'CSV import preview',
    isDirty: () => pendingImportRef.current.hasPendingImportDraft,
    save: () => pendingImportRef.current.confirmImport(),
    discard: () => pendingImportRef.current.cancelImport(),
  }), [selectedDataPoolId])
  useNavigationGuard(importDraftGuard, hasPendingImportDraft)
  const filteredMatchedCount = useMemo(
    () => (c.hasServerQuery || c.poolHasMultiplePages
      ? c.effectiveTotalRows
      : gridView(c.gridRows, c.gridColumns, c.searchQuery, c.searchColumn, c.sort, c.columnFilters).length),
    [c.hasServerQuery, c.poolHasMultiplePages, c.effectiveTotalRows, c.gridRows, c.gridColumns, c.searchQuery, c.searchColumn, c.sort, c.columnFilters],
  )
  const searchDebouncing = c.poolHasMultiplePages && c.searchQuery.trim() !== c.debouncedSearchQuery.trim()
  const { editSession } = c
  const detailRef = useRef<HTMLDivElement | null>(null)
  const archived = Boolean(selectedDataPool?.archived_at)
  const canEditPool = canManage && !archived
  useEffect(() => {
    const node = detailRef.current
    if (!node || !canEditPool) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (!(event.metaKey || event.ctrlKey) || event.altKey) return
      const target = event.target as HTMLElement | null
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable)) {
        return
      }
      const key = event.key.toLowerCase()
      if (key === 'z' && !event.shiftKey && editSession.canUndo) {
        event.preventDefault()
        editSession.undo()
      } else if (((key === 'z' && event.shiftKey) || (key === 'y' && !event.shiftKey)) && editSession.canRedo) {
        event.preventDefault()
        editSession.redo()
      }
    }
    node.addEventListener('keydown', onKeyDown)
    return () => node.removeEventListener('keydown', onKeyDown)
  }, [canEditPool, editSession])
  if (!selectedDataPoolId) return null
  const uses = poolUses(selectedDataPoolId)
  const scriptUses = poolScriptUses(selectedDataPoolId)

  return <>
    <div ref={detailRef} className="settings-subsection test-data-detail" aria-label="Data pool details">
      <div className="settings-manager-summary">
        <div>
          <h3 className="test-data-detail-heading">
            <span className="setting-label">{selectedDataPool ? `Rows of ${selectedDataPool.name}` : 'Rows'}</span>
          </h3>
          <p className="test-data-banner">{archived
            ? 'This data pool is archived. Scenarios cannot bind it, and runs do not read it.'
            : 'Runs copy these rows when they start. A scenario can also bind this data pool as a live table for one run and write that run\'s rows back.'}</p>
          <span className="setting-desc">{canEditPool ? 'Each column is a parameter that scripts read by name. Stage cell edits, added rows, or deletions, then confirm Save changes to replace or save a copy.' : 'Each column is a parameter that scripts read by name.'}</span>
          {activeProject && uses && <SharedAssetUsedBy kind="scenario" projectId={activeProject.id} uses={uses} none="No scenario binds this data pool yet." />}
          {activeProject && scriptUses !== undefined && <SharedAssetUsedBy kind="script" label="Linked by" projectId={activeProject.id} uses={scriptUses} none="No script links this data pool yet." />}
        </div>
        <strong>
          {dataPoolRowsTotal > dataPoolRows.length
            ? `Showing ${groupThousands(dataPoolRows.length)} of ${groupThousands(dataPoolRowsTotal)} rows`
            : `${groupThousands(c.effectiveTotalRows)} ${c.effectiveTotalRows === 1 ? 'row' : 'rows'}`}
        </strong>
      </div>
      <div className="settings-inline-actions" style={{ flexWrap: 'wrap', gap: 8 }}>
        <input
          ref={c.importInputRef}
          type="file"
          accept=".csv,.dat,.txt,.tsv"
          style={{ display: 'none' }}
          aria-label="Data pool CSV file"
          onChange={event => {
            const file = event.target.files?.[0]
            if (file) void c.beginImport(file)
            event.target.value = ''
          }}
        />
        {canEditPool && <button className="btn btn-secondary" type="button" disabled={dataPoolImportBusy || c.commitBusy} onClick={() => c.importInputRef.current?.click()}>
          {dataPoolImportBusy && !dataPoolImportDraft ? 'Reading…' : 'Import CSV…'}
        </button>}
        <button className="btn btn-secondary" type="button" disabled={dataPoolExportBusy || dataPoolRowsTotal === 0} onClick={() => { void c.exportPool() }}>
          {dataPoolExportBusy ? 'Exporting…' : 'Export CSV'}
        </button>
        {canEditPool && (
          <>
            <button
              className="btn btn-secondary"
              type="button"
              disabled={!editSession.canUndo || c.commitBusy}
              aria-keyshortcuts="Control+Z Meta+Z"
              onClick={editSession.undo}
            >
              Undo
            </button>
            <button
              className="btn btn-secondary"
              type="button"
              disabled={!editSession.canRedo || c.commitBusy}
              aria-keyshortcuts="Control+Shift+Z Meta+Shift+Z Control+Y"
              onClick={editSession.redo}
            >
              Redo
            </button>
            {editSession.isDirty && (
              <>
                <span className="setting-desc" role="status" aria-live="polite">
                  {`${editSession.summary.totalChanges} unsaved ${editSession.summary.totalChanges === 1 ? 'change' : 'changes'}`}
                  {editSession.clientScriptImpact.breaking ? ' · affects linked scripts' : ''}
                </span>
                <button
                  className="btn btn-ghost"
                  type="button"
                  disabled={c.commitBusy}
                  onClick={editSession.discard}
                >
                  Discard changes
                </button>
                <button
                  className="btn btn-primary"
                  type="button"
                  disabled={c.commitBusy || dataPoolImportBusy}
                  onClick={c.openCommitDialog}
                >
                  Save changes…
                </button>
              </>
            )}
          </>
        )}
      </div>
      {dataPoolActionError && <p className="settings-error-inline" role="alert">{dataPoolActionError.charAt(0).toUpperCase() + dataPoolActionError.slice(1)}</p>}
      {dataPoolImportDraft && dataPoolImportDraft.poolId === selectedDataPoolId && (
        <div className="settings-subsection" style={{ marginTop: 12 }}>
          <div className="settings-manager-summary">
            <div>
              <span className="setting-label">Import preview</span>
              <span className="setting-desc" role="status">
                {dataPoolImportDraft.file.name} — {groupThousands(dataPoolImportDraft.preview.row_count ?? 0)} row(s), columns: {(dataPoolImportDraft.preview.columns || []).join(', ') || 'none'}
              </span>
            </div>
            <strong>Dry run</strong>
          </div>
          {(dataPoolImportDraft.preview.warnings || []).map(warning => (
            <p key={warning} className="new-test-inline-note">{warning}</p>
          ))}
          {dataPoolImportMode === 'replace' && dataPoolRowsTotal > 0 && (
            <p className="new-test-inline-note" role="alert">
              Replace will first delete the {groupThousands(dataPoolRowsTotal)} existing row(s) in this data pool.
            </p>
          )}
          {editSession.isDirty && (
            <p className="new-test-inline-note" role="alert">
              Confirming this import will discard your {groupThousands(editSession.summary.totalChanges)} unsaved table {editSession.summary.totalChanges === 1 ? 'change' : 'changes'}.
            </p>
          )}
          {dataPoolImportDraft.preview.append_warning && (
            <p className="new-test-inline-note" role="alert">{dataPoolImportDraft.preview.append_warning}</p>
          )}
          {(dataPoolImportDraft.preview.sample_rows || []).length > 0 && (
            <div className="script-parameter-table-wrap">
              <table className="script-parameter-table">
                <thead>
                  <tr>
                    {(dataPoolImportDraft.preview.columns || []).map(column => <th key={column}>{column}</th>)}
                  </tr>
                </thead>
                <tbody>
                  {(dataPoolImportDraft.preview.sample_rows || []).map((sample, index) => (
                    <tr key={index}>
                      {(dataPoolImportDraft.preview.columns || []).map(column => (
                        <td key={column} className="cell-mono">{sample[column]}</td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <div className="settings-inline-actions" style={{ marginTop: 8 }}>
            <select
              className="settings-input"
              value={dataPoolImportMode}
              disabled={dataPoolImportBusy}
              onChange={event => c.setImportMode(event.target.value === 'replace' ? 'replace' : 'append')}
              aria-label="Import mode"
            >
              <option value="append">Append to existing rows</option>
              <option value="replace">Replace all rows</option>
            </select>
            <button className="btn btn-primary" type="button" disabled={dataPoolImportBusy} onClick={() => { void c.confirmImport() }}>
              {dataPoolImportBusy
                ? 'Importing…'
                : dataPoolImportMode === 'replace'
                  ? `Replace with ${groupThousands(dataPoolImportDraft.preview.row_count ?? 0)} row(s)`
                  : `Append ${groupThousands(dataPoolImportDraft.preview.row_count ?? 0)} row(s)`}
            </button>
            <button className="btn btn-secondary" type="button" disabled={dataPoolImportBusy} onClick={c.cancelImport}>
              Cancel
            </button>
          </div>
        </div>
      )}

      <div style={{ marginTop: 16 }}>
        <DataRowGrid
          key={selectedDataPoolId}
          label={selectedDataPool ? `Rows of ${selectedDataPool.name}` : 'Data pool rows'}
          columns={c.gridColumns}
          rows={c.gridRows}
          disabled={dataPoolRowDeleteBusy || dataPoolImportBusy || c.commitBusy}
          detailsLabel="Status, version and last update"
          maxColumns={DATA_POOL_MAX_COLUMNS}
          searchable
          searchQuery={c.searchQuery}
          onSearchQueryChange={c.setSearchQuery}
          searchColumn={c.searchColumn}
          onSearchColumnChange={c.setSearchColumn}
          externalFilter={c.hasServerQuery}
          sortable={!c.hasServerQuery}
          matchedRowCount={c.hasServerQuery ? c.effectiveTotalRows : undefined}
          totalRowCount={c.hasServerQuery ? c.unfilteredRowsTotal : c.effectiveTotalRows}
          sort={c.sort}
          onSortChange={c.setSort}
          filterable
          columnFilters={c.columnFilters}
          onColumnFiltersChange={c.setColumnFilters}
          columnFacets={c.columnFacets}
          onFilterOpen={() => { void c.ensureServerFacets() }}
          filterActions={canEditPool ? (
            <button
              type="button"
              className="btn btn-sm btn-primary"
              disabled={c.commitBusy || dataPoolImportBusy || searchDebouncing || dataPoolRowsLoadBusy || !c.rowsLoaded}
              onClick={c.openFilteredSaveDialog}
            >
              Save filtered as data pool…
            </button>
          ) : undefined}
          columnBadges={c.columnBadges}
          resizableColumns
          clearCellToUnset={canEditPool}
          emptyMessage={dataPoolRowsLoadBusy ? <LoadingState what="rows" inline /> : <EmptyState compact title="This data pool has no columns yet." hint={canEditPool ? 'Add a column for each parameter, or import a CSV file.' : undefined} />}
          // Without the role to change pools (or when archived), the grid only shows them.
          onCellCommit={canEditPool ? c.commitCell : undefined}
          onCellClear={canEditPool ? c.clearCell : undefined}
          onAddRows={canEditPool ? c.addRows : undefined}
          onAddBlankRow={canEditPool ? c.addBlankRow : undefined}
          onPasteCells={canEditPool ? c.pasteCells : undefined}
          onAddColumn={canEditPool ? c.addColumn : undefined}
          // An unused column can go only once every row is loaded and unfiltered.
          onRemoveColumn={!canEditPool || !c.rowsLoaded || dataPoolRowsHasMore || c.hasServerQuery ? undefined : c.removeColumn}
          selectableRows={canEditPool}
          onRowsDelete={canEditPool ? c.deleteStagedRows : undefined}
          onScrollNearBottom={() => {
            if (dataPoolRowsHasMore && (c.hasServerQuery || dataPoolRowsNextCursor) && !dataPoolRowsLoadBusy) {
              void c.loadMoreRows()
            }
          }}
          rowActions={!canEditPool ? undefined : (gridRow, rowNumber) => (
            <button
              className="btn btn-sm btn-ghost"
              style={{ color: 'var(--danger-text)' }}
              type="button"
              aria-label={`Delete row ${rowNumber}`}
              disabled={dataPoolRowDeleteBusy || c.commitBusy}
              onClick={() => c.requestDeleteRow(gridRow.id)}
            >
              Delete
            </button>
          )}
        />
        {(dataPoolRowsHasMore && (c.hasServerQuery || dataPoolRowsNextCursor)) && (
          <p className="setting-desc" role="status" aria-live="polite" style={{ marginTop: 8 }}>
            {dataPoolRowsLoadBusy
              ? 'Loading more rows…'
              : `Showing ${groupThousands(dataPoolRows.length)} of ${groupThousands(dataPoolRowsTotal)} rows · scroll for more`}
          </p>
        )}
      </div>
    </div>
    <DataPoolCommitDialog
      open={c.commitDialogOpen}
      poolId={selectedDataPoolId}
      poolName={selectedDataPool?.name || selectedDataPoolId}
      summary={editSession.summary}
      clientImpact={editSession.clientScriptImpact}
      conflictImpact={c.commitConflictImpact}
      busy={c.commitBusy}
      error={c.commitError}
      onDryRun={c.dryRunCommit}
      onConfirm={c.commitEdits}
      onCancel={c.closeCommitDialog}
    />
    <SaveFilteredPoolDialog
      open={c.filteredSaveOpen}
      sourceName={selectedDataPool?.name || selectedDataPoolId}
      matchedCount={filteredMatchedCount}
      filterQuery={c.activeFilterQuery}
      busy={c.commitBusy}
      error={c.filteredSaveError}
      onSave={c.saveFilteredAsPool}
      onCancel={c.closeFilteredSaveDialog}
    />
  </>
}

/** Asks before a pool is deleted, and refuses while scenarios bind it or scripts link it. */
export function DataPoolDeleteDialog({ c, onDeleted }: { c: DataPoolsController; onDeleted?: (pool: SharedDataPool) => void }) {
  const pool = c.confirmDeletePool
  const uses = pool ? c.poolUses(pool.id) : undefined
  const scriptUses = pool ? c.poolScriptUses(pool.id) : undefined
  const projectId = c.activeProject?.id
  return <SettingsConfirmDialog
    open={Boolean(pool)}
    title="Delete data pool"
    confirmLabel="Delete data pool"
    confirmDisabled={c.catalogBusy || Boolean(uses?.length) || Boolean(scriptUses?.length)}
    onCancel={c.cancelDeletePool}
    onConfirm={() => {
      if (!pool) return
      void c.deletePool(pool).then(deleted => { if (deleted) onDeleted?.(pool) })
    }}
  >
    {pool && projectId && (uses?.length || scriptUses?.length)
      ? <>
        {Boolean(uses?.length) && <>
          <p><strong>{pool.name}</strong> cannot be deleted while scenarios bind it. Open each scenario's Data step and remove the binding first.</p>
          <SharedAssetUsedBy kind="scenario" label="Bound by" projectId={projectId} uses={uses!} none="" />
        </>}
        {Boolean(scriptUses?.length) && <>
          <p><strong>{pool.name}</strong> cannot be deleted while scripts link it. Open each script and delete the dataset that links it first.</p>
          <SharedAssetUsedBy kind="script" label="Linked by" projectId={projectId} uses={scriptUses!} none="" />
        </>}
      </>
      : <>
        <p>Delete data pool <strong>{pool?.name}</strong>? {uses ? 'No scenario binds it.' : 'Data pools bound to scenarios must be unbound first.'}</p>
        <p style={{ color: 'var(--danger-text)', fontWeight: 600 }}>This action cannot be undone.</p>
      </>}
  </SettingsConfirmDialog>
}
