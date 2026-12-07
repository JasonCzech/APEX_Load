import ImportIssueSeverityTag from './ImportIssueSeverityTag'
import type { ImportReviewRailData, ImportReviewRailScriptsSection } from './importRightRailState'

export interface ImportReviewRailPanelProps {
  data: ImportReviewRailData
}

function ScriptSwitcherCard({
  section,
  testId,
}: {
  section: ImportReviewRailScriptsSection
  testId: string
}) {
  return (
    <article className="settings-companion-card import-review-rail-card" data-testid={testId}>
      <header className="import-review-rail-card-header">
        <h3 className="import-coverage-rail-heading">{section.title}</h3>
        {section.countLabel && <span className="import-coverage-rail-count">{section.countLabel}</span>}
      </header>

      {section.pickerOptions && section.pickerOptions.length > 1 && section.onSelectById && (
        <label className="import-review-rail-picker">
          <span>{section.pickerLabel || 'Review imported project'}</span>
          <select
            className="settings-input"
            value={section.selectedId ?? ''}
            disabled={section.pickerDisabled}
            onChange={event => section.onSelectById?.(event.target.value)}
          >
            {section.pickerOptions.map(option => (
              <option key={option.id} value={option.id}>{option.label}</option>
            ))}
          </select>
        </label>
      )}

      {section.pagination && (
        <nav className="import-review-rail-pagination" aria-label={section.pagination.ariaLabel}>
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            disabled={section.pagination.prevDisabled}
            onClick={section.pagination.onPrev}
          >
            {section.pagination.prevLabel}
          </button>
          <span role="status" aria-live="polite">{section.pagination.statusText}</span>
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            disabled={section.pagination.nextDisabled}
            onClick={section.pagination.onNext}
          >
            {section.pagination.nextLabel}
          </button>
        </nav>
      )}

      <div
        className={`import-review-rail-script-list${section.listClassName ? ` ${section.listClassName}` : ''}`}
        aria-label={section.listAriaLabel || section.title}
      >
        {section.items.map(item => (
          <div
            key={item.id}
            className={`import-review-rail-script-row${item.rowClassName ? ` ${item.rowClassName}` : ''}${item.selected ? ' active' : ''}`}
          >
            <button
              type="button"
              className="import-review-rail-script-select lr-file-row-select"
              aria-pressed={item.selected}
              aria-label={item.ariaLabel}
              disabled={item.disabled}
              onClick={item.onSelect}
              onKeyDown={event => {
                if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return
                event.preventDefault()
                const list = event.currentTarget.closest('.import-review-rail-script-list')
                const buttons = Array.from(list?.querySelectorAll<HTMLButtonElement>('.import-review-rail-script-select:not(:disabled)') || [])
                if (!buttons.length) return
                const currentIndex = buttons.indexOf(event.currentTarget)
                const nextIndex = event.key === 'Home'
                  ? 0
                  : event.key === 'End'
                    ? buttons.length - 1
                    : (currentIndex + (event.key === 'ArrowDown' ? 1 : -1) + buttons.length) % buttons.length
                buttons[nextIndex]?.focus()
              }}
            >
              <span className="import-review-rail-script-main">
                <strong>{item.title}</strong>
                {(item.meta || item.statusLabel || item.isBlocker) && (
                  <>
                    {' '}
                    <small className="import-review-rail-script-meta">
                      {item.meta ? `${item.meta}${item.statusLabel || item.isBlocker ? ' · ' : ''}` : ''}
                      {item.isBlocker ? (
                        <ImportIssueSeverityTag severity="blocker" />
                      ) : item.statusLabel ? (
                        <span className={`lr-file-status-pill${item.statusClassName ? ` ${item.statusClassName}` : ''}`}>
                          {item.isRunning && <span className="lr-status-dot" aria-hidden="true" />}
                          {item.statusLabel}
                        </span>
                      ) : null}
                    </small>
                  </>
                )}
                {item.error && <small className="import-review-rail-script-error" role="alert">{item.error}</small>}
              </span>
            </button>
            {(item.onRevalidate || item.onRemove) && (
              <div className="import-review-rail-script-actions">
                {item.onRevalidate && (
                  <button
                    type="button"
                    className="btn btn-sm btn-secondary lr-file-revalidate"
                    disabled={item.revalidateDisabled}
                    aria-label={item.revalidateLabel || `Validate again: ${item.title}`}
                    title={item.revalidateTitle}
                    onClick={item.onRevalidate}
                  >
                    Validate again
                  </button>
                )}
                {item.onRemove && (
                  <button
                    type="button"
                    className="btn btn-sm btn-ghost lr-file-remove"
                    disabled={item.removeDisabled}
                    aria-label={item.removeLabel || `Remove ${item.title}`}
                    onClick={item.onRemove}
                  >
                    Remove
                  </button>
                )}
              </div>
            )}
          </div>
        ))}
      </div>
    </article>
  )
}

export default function ImportReviewRailPanel({ data }: ImportReviewRailPanelProps) {
  const {
    readiness,
    sessionExpiry,
    protectedSessionNote,
    credentialRecoveryNote,
    scriptsSection,
    lanesSection,
    destination,
    extraTargets,
    saveDisabledReason,
    referenceSection,
  } = data

  const hasReadinessLinks = Boolean(
    readiness && (
      (readiness.credentialsToConfigure ?? 0) > 0
      || (readiness.preservedCredentials ?? 0) > 0
      || (readiness.keptAsRecordedCredentials ?? 0) > 0
      || (readiness.requiredDataCount ?? 0) > 0
      || (readiness.optionalDataCount ?? 0) > 0
    ),
  )

  const hasReferenceList = Boolean(
    referenceSection && (
      (referenceSection.facts && referenceSection.facts.length > 0)
      || (referenceSection.notes && referenceSection.notes.length > 0)
    ),
  )

  return (
    <div className="settings-right-rail-panel-body import-review-rail-body">
      {(readiness || sessionExpiry || protectedSessionNote) && (
        <article
          className={`settings-companion-card import-review-rail-card import-review-rail-readiness tone-${readiness?.tone ?? 'info'}`}
          data-testid="import-rail-readiness"
        >
          <header className="import-review-rail-card-header">
            <h3 className="import-coverage-rail-heading">Validation status</h3>
          </header>
          {readiness?.headline && (
            <p className="import-review-rail-headline" role="status">{readiness.headline}</p>
          )}
          {readiness?.summaryText && (
            <p
              className={`import-review-rail-summary-line${readiness.summaryClassName ? ` ${readiness.summaryClassName}` : ''}`}
              role={readiness.summaryAriaLabel ? 'group' : 'status'}
              aria-label={readiness.summaryAriaLabel}
            >
              {readiness.summaryText}
            </p>
          )}
          {hasReadinessLinks && readiness && (
            <div className="import-review-rail-jumps">
              {(readiness.credentialsToConfigure ?? 0) > 0 && (
                readiness.onSelectCredentials ? (
                  <button type="button" className="import-review-rail-jump" onClick={readiness.onSelectCredentials}>
                    <strong>{readiness.credentialsToConfigure}</strong> credential binding{readiness.credentialsToConfigure === 1 ? '' : 's'} to configure
                  </button>
                ) : (
                  <span className="import-review-rail-jump-static">
                    <strong>{readiness.credentialsToConfigure}</strong> credential binding{readiness.credentialsToConfigure === 1 ? '' : 's'} to configure
                  </span>
                )
              )}
              {(readiness.preservedCredentials ?? 0) > 0 && (
                readiness.onSelectCredentials ? (
                  <button type="button" className="import-review-rail-jump" onClick={readiness.onSelectCredentials}>
                    <strong>{readiness.preservedCredentials}</strong> preserved credential{readiness.preservedCredentials === 1 ? '' : 's'} to review
                  </button>
                ) : (
                  <span className="import-review-rail-jump-static">
                    <strong>{readiness.preservedCredentials}</strong> preserved credential{readiness.preservedCredentials === 1 ? '' : 's'} to review
                  </span>
                )
              )}
              {(readiness.keptAsRecordedCredentials ?? 0) > 0 && (
                readiness.onSelectCredentials ? (
                  <button type="button" className="import-review-rail-jump" onClick={readiness.onSelectCredentials}>
                    <strong>{readiness.keptAsRecordedCredentials}</strong> credential{readiness.keptAsRecordedCredentials === 1 ? '' : 's'} kept as recorded
                  </button>
                ) : (
                  <span className="import-review-rail-jump-static">
                    <strong>{readiness.keptAsRecordedCredentials}</strong> credential{readiness.keptAsRecordedCredentials === 1 ? '' : 's'} kept as recorded
                  </span>
                )
              )}
              {(readiness.requiredDataCount ?? 0) > 0 && readiness.onSelectData && (
                <button type="button" className="import-review-rail-jump" onClick={readiness.onSelectData}>
                  <strong>{readiness.requiredDataCount}</strong> required data input{readiness.requiredDataCount === 1 ? '' : 's'}
                </button>
              )}
              {(readiness.optionalDataCount ?? 0) > 0 && readiness.onSelectData && (
                <button type="button" className="import-review-rail-jump" onClick={readiness.onSelectData}>
                  <strong>{readiness.optionalDataCount}</strong> optional data suggestion{readiness.optionalDataCount === 1 ? '' : 's'}
                </button>
              )}
            </div>
          )}
          {sessionExpiry && (
            <p
              className={`import-review-rail-expiry${sessionExpiry.expired ? ' is-expired' : sessionExpiry.urgent ? ' is-urgent' : ''}`}
              role={sessionExpiry.expired ? 'alert' : 'status'}
            >
              {sessionExpiry.label}
            </p>
          )}
          {protectedSessionNote && (
            <p className="import-review-rail-caption" role="status">{protectedSessionNote}</p>
          )}
        </article>
      )}

      {scriptsSection && scriptsSection.items.length > 0 && (
        <ScriptSwitcherCard section={scriptsSection} testId="import-rail-scripts" />
      )}

      {lanesSection && lanesSection.items.length > 1 && (
        <ScriptSwitcherCard section={lanesSection} testId="import-rail-lanes" />
      )}

      {(destination || extraTargets || data.secondaryTargets || saveDisabledReason || credentialRecoveryNote) && (
        <article className="settings-companion-card import-review-rail-card" data-testid="import-rail-save">
          {destination && <div className="import-review-rail-destination">{destination}</div>}
          {extraTargets && <div className="import-review-rail-targets">{extraTargets}</div>}
          {data.secondaryTargets && <div className="import-review-rail-targets">{data.secondaryTargets}</div>}
          {saveDisabledReason && (
            <div className="import-review-rail-disabled-reason" role="status">
              <strong>Why saving is unavailable:</strong> {saveDisabledReason}
            </div>
          )}
          {credentialRecoveryNote && (
            <p className="import-review-rail-caption" role="status">{credentialRecoveryNote}</p>
          )}
        </article>
      )}

      {hasReferenceList && referenceSection && (
        <details className="import-coverage-rail-subgroup import-review-rail-reference" data-testid="import-rail-reference">
          <summary>
            <span className="import-coverage-rail-summary-label">
              {referenceSection.title || 'Converter notes & facts'}
            </span>
          </summary>
          <div className="import-coverage-rail-subgroup-body">
            {referenceSection.facts && referenceSection.facts.length > 0 && (
              <dl className="import-review-rail-facts-grid">
                {referenceSection.facts.map(fact => (
                  <div key={fact.label}>
                    <dt>{fact.label}</dt>
                    <dd>{fact.value}</dd>
                  </div>
                ))}
              </dl>
            )}
            {referenceSection.notes && referenceSection.notes.length > 0 && (
              <ul className="import-coverage-rail-items">
                {referenceSection.notes.map(note => (
                  <li key={note.id}>
                    <strong>{note.title}{note.description ? ':' : ''}</strong>{note.description ? ` ${note.description}` : ''}
                  </li>
                ))}
              </ul>
            )}
          </div>
        </details>
      )}

      {referenceSection?.extraContent && (
        <div className="import-review-rail-extra-reference" data-testid="import-rail-extra-reference">
          {referenceSection.extraContent}
        </div>
      )}
    </div>
  )
}
