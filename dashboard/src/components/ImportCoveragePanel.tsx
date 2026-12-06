import type { ImportGuideSpec } from './importGuides'
import type { ImportCoverageData, ImportCoverageSection } from './importRightRailState'

interface ImportCoveragePanelProps {
  guide: ImportGuideSpec
  maxLimitLabel: string
  coverage?: ImportCoverageData | null
}

function renderCoverageSectionDetails(section: ImportCoverageSection) {
  return (
    <details
      key={section.key}
      className="import-coverage-rail-details"
      data-coverage={section.key}
    >
      <summary>
        <span className="import-coverage-rail-summary-label">{section.title}</span>
        <span className="import-coverage-rail-count">{section.items.length}</span>
      </summary>
      <div className="import-coverage-rail-details-body">
        {section.hint && <p className="import-coverage-rail-hint">{section.hint}</p>}
        <ul className="import-coverage-rail-items">
          {section.items.map(item => (
            <li key={item.id}>
              <strong>{item.label}</strong>
              {item.meta ? <> ({item.meta})</> : null}
              {item.detail ? <> — {item.detail}</> : null}
            </li>
          ))}
        </ul>
      </div>
    </details>
  )
}

export default function ImportCoveragePanel({
  guide,
  maxLimitLabel,
  coverage = null,
}: ImportCoveragePanelProps) {
  const sections = coverage?.sections ?? []
  const subgroups = coverage?.subgroups ?? []
  const notes = coverage?.notes ?? []
  const protocols = coverage?.supportedProtocols ?? []

  return (
    <div className="settings-right-rail-panel-body">
      <article className="settings-companion-card">
        <header className="settings-companion-card-header">
          <div className="settings-companion-card-heading">
            <h3 className="settings-companion-eyebrow">Limits &amp; compatibility</h3>
            <strong>{guide.title}</strong>
          </div>
        </header>
        {coverage?.subtitle && (
          <p className="import-coverage-rail-subtitle">{coverage.subtitle}</p>
        )}
        <dl className="import-right-rail-facts">
          <div><dt>Max upload</dt><dd>{maxLimitLabel}</dd></div>
          <div><dt>Accepted</dt><dd>{guide.extensions}</dd></div>
          <div><dt>Targets</dt><dd>{guide.targetProtocols}</dd></div>
        </dl>
        {protocols.length > 0 && (
          <div className="import-coverage-rail-protocols" data-testid="import-coverage-protocols">
            <h4>Supported protocols</h4>
            <div className="import-coverage-rail-chips">
              {protocols.map(protocol => (
                <span key={protocol} className="tag-chip">{protocol}</span>
              ))}
            </div>
          </div>
        )}
      </article>

      {sections.length > 0 && (
        <section className="settings-companion-card import-coverage-rail-block" aria-label="Coverage breakdown">
          <h4 className="import-coverage-rail-heading">Coverage breakdown</h4>
          <div className="import-coverage-rail-summary">
            {sections.map(section => (
              <div
                key={section.key}
                className={`import-coverage-rail-tile tone-${section.tone}`}
                data-coverage-summary={section.key}
              >
                <span className="import-coverage-rail-tile-label">{section.title}</span>
                <strong>
                  {section.items.length} {section.items.length === 1 ? section.unitSingular : section.unitPlural}
                </strong>
                {section.preview && (
                  <small title={section.preview}>{section.preview}</small>
                )}
              </div>
            ))}
          </div>

          <div className="import-coverage-rail-accordions">
            <h4 className="import-coverage-rail-heading">Coverage details</h4>
            {sections.map(renderCoverageSectionDetails)}
          </div>
        </section>
      )}

      {subgroups.map(subgroup => (
        <details
          key={subgroup.id}
          className="settings-companion-card import-coverage-rail-subgroup"
          data-coverage-subgroup={subgroup.id}
          aria-label={subgroup.ariaLabel}
        >
          <summary>
            <span className="import-coverage-rail-summary-label">{subgroup.title}</span>
          </summary>
          <div className="import-coverage-rail-subgroup-body">
            {subgroup.description && (
              <p className="import-coverage-rail-hint">{subgroup.description}</p>
            )}
            {subgroup.items && subgroup.items.length > 0 && (
              <ul className="import-coverage-rail-items">
                {subgroup.items.map(item => (
                  <li key={item.id}>
                    <strong>{item.label}</strong>
                    {item.meta ? <> — {item.meta}</> : null}
                    {item.detail ? <>. {item.detail}</> : null}
                  </li>
                ))}
              </ul>
            )}
            {subgroup.sections && subgroup.sections.length > 0 && (
              <div className="import-coverage-rail-accordions">
                {subgroup.sections.map(renderCoverageSectionDetails)}
              </div>
            )}
            {subgroup.examples && subgroup.examples.length > 0 && (
              <div className="import-coverage-rail-subgroup-section">
                <h4>Tested examples</h4>
                <ul className="import-coverage-rail-items">
                  {subgroup.examples.map(example => (
                    <li key={example.test}>
                      <strong>{example.title}</strong> — {example.coverage} (<code>{example.test}</code>)
                    </li>
                  ))}
                </ul>
              </div>
            )}
            {subgroup.notes && subgroup.notes.length > 0 && (
              <div className="import-coverage-rail-subgroup-section">
                <h4>Known caveats</h4>
                <ul className="import-right-rail-list">
                  {subgroup.notes.map((note, index) => <li key={`${subgroup.id}-note-${index}`}>{note}</li>)}
                </ul>
              </div>
            )}
          </div>
        </details>
      ))}

      {notes.length > 0 ? (
        <details className="settings-companion-card import-coverage-rail-subgroup" data-coverage="notes">
          <summary>
            <span className="import-coverage-rail-summary-label">Importer notes</span>
            <span className="import-coverage-rail-count">{notes.length}</span>
          </summary>
          <div className="import-coverage-rail-subgroup-body">
            <ul className="import-right-rail-list">
              {notes.map((note, index) => <li key={`import-note-${index}`}>{note}</li>)}
            </ul>
          </div>
        </details>
      ) : (
        <article className="settings-companion-card">
          <h4>Coverage notes</h4>
          <ul className="import-right-rail-list">
            {guide.coverageNotes.map(note => <li key={note}>{note}</li>)}
          </ul>
        </article>
      )}
    </div>
  )
}
