import { type ReportLens } from '../../appRouting'
import type { PowerBIPublishResponse, PowerBIPublishStatusResponse } from '../../types/settings'
import ModalDialog from '../ux/ModalDialog'
import { populationLabels, type MetricPopulation } from './reportPresentation'
import RunReportConfluencePublish from './RunReportConfluencePublish'
import RunReportExportActions from './RunReportExportActions'
import RunReportLensSwitcher from './RunReportLensSwitcher'
import RunReportPowerBIPublish from './RunReportPowerBIPublish'

interface Props {
  open: boolean
  onClose: () => void
  testId: string
  testName?: string
  activeLens: ReportLens
  onLensChange: (lens: ReportLens) => void
  population: MetricPopulation
  /** The page's name for the population ("Transactions", "All recorded rows"); the shared name otherwise. */
  populationLabel?: string
  /** Optional summary of active report scope (e.g. filtered window & VUsers). */
  scopeSummary?: string
  canIncludeHar: boolean
  canPublishConfluence: boolean
  onOpenComposer: () => void
  /** Opens the report builder: choose and arrange blocks, preview, export. */
  onOpenBuilder?: () => void
  downloadHTML: (id: string, lens: string) => Promise<Blob>
  downloadFormat: (id: string, lens: string, format: 'pdf' | 'csv' | 'docx' | 'analysis_zip') => Promise<Blob>
  downloadDataset?: (id: string, options?: { includeHar?: boolean }) => Promise<Blob>
  publishPowerBI: (id: string, options?: { force?: boolean }) => Promise<PowerBIPublishResponse>
  getPowerBIStatus: (id: string) => Promise<PowerBIPublishStatusResponse>
}

export default function RunReportExportDialog({
  open,
  onClose,
  testId,
  testName,
  activeLens,
  onLensChange,
  population,
  populationLabel,
  scopeSummary,
  canIncludeHar,
  canPublishConfluence,
  onOpenComposer,
  onOpenBuilder,
  downloadHTML,
  downloadFormat,
  downloadDataset,
  publishPowerBI,
  getPowerBIStatus,
}: Props) {
  return (
    <ModalDialog
      open={open}
      onClose={onClose}
      title="Export & share report"
      subtitle={`${populationLabel ?? populationLabels[population]} · ${scopeSummary || 'whole captured run'}`}
      size="lg"
      dataTestId="run-report-export-dialog"
      footer={
        <div className="run-report-export-dialog-footer">
          <button
            type="button"
            className="btn btn-secondary"
            onClick={() => {
              onClose()
              onOpenComposer()
            }}
          >
            Preview / edit commentary
          </button>
          <button type="button" className="btn btn-primary" onClick={onClose}>
            Done
          </button>
        </div>
      }
    >
      <div className="run-report-export-dialog-body">
        <div className="run-report-export-audience-row">
          <RunReportLensSwitcher activeLens={activeLens} onLensChange={onLensChange} />
        </div>

        {onOpenBuilder && (
          <section className="run-report-export-builder" aria-label="Build a report">
            <p>Choose the blocks, keep the views you set on the page, add notes, and preview before you export.</p>
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => {
                onClose()
                onOpenBuilder()
              }}
            >
              Build a report
            </button>
          </section>
        )}

        <section className="run-report-export-options-region" aria-label="Report export options">
          <RunReportExportActions
            embedded
            testId={testId}
            lens={activeLens}
            testName={testName}
            downloadHTML={downloadHTML}
            downloadFormat={downloadFormat}
            downloadDataset={downloadDataset}
            canIncludeHar={canIncludeHar}
          />
        </section>

        <div className="run-report-export-integrations">
          <details className="run-report-subdisclosure">
            <summary><span className="rr-disclosure-title">Publish to Power BI</span></summary>
            <RunReportPowerBIPublish
              embedded
              testId={testId}
              publish={publishPowerBI}
              getStatus={getPowerBIStatus}
            />
          </details>
          <details className="run-report-subdisclosure">
            <summary><span className="rr-disclosure-title">Publish to Confluence</span></summary>
            <RunReportConfluencePublish
              embedded
              testId={testId}
              canPublish={canPublishConfluence}
            />
          </details>
        </div>
      </div>
    </ModalDialog>
  )
}
