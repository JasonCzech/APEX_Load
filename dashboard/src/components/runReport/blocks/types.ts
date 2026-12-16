import type { ComponentType } from 'react'

import type { GoalConfig, MetricsHistoryPoint, RunArchiveActionStats, RunArchiveReport, RunArchiveSLARow, TransactionResponseTimeSLAResult } from '../../../types'
import type { ReportBlockId, ReportBlockViewKey } from '../../../types/generated/reportBlockCatalog'
import type { TransactionSlaPolicyMap } from '../../testExecutionChartModel'
import type { TimelineCountBasis } from '../metricVocabulary'
import type { MetricPopulation } from '../reportPresentation'
import type { ApiServices } from '../../../hooks/ApiProvider'
import type { ReportKpi, TimelineBreachWindow } from '../runReportModel'
import type { BrowserBlockContext } from './contextBrowser'
import type { SetupBlockContext } from './contextSetup'
import type { TimeErrorsBlockContext } from './contextTimeErrors'
import type { VerdictPerformanceBlockContext } from './contextVerdictPerformance'
import type { TransactionCollapse } from '../transactionCollapseModel'
import type { ScoreboardGroup } from '../charts/scoreboardGroupsModel'
import type { TimelineAnnotation } from '../SynchronizedTimeline'

// Report definitions and compose requests, as the controller decodes them
// (pkg/api/report_definition.go, pkg/api/report_compose_snapshot.go). The
// compose route rejects unknown fields, so these carry exactly the server's
// JSON names and nothing else.

export type ReportBaseProfile = 'executive' | 'engineer' | 'audit'

export interface ReportViewWindow {
  mode: 'full' | 'steady' | 'absolute'
  /** Milliseconds from the run start; absolute windows only. */
  from_ms?: number
  to_ms?: number
}

export interface ReportViewSort { key: string; dir: 'asc' | 'desc' }

/** A block's view in a definition; a block honours only its catalog view keys. */
export interface ReportBlockView {
  window?: ReportViewWindow
  transactions?: string[]
  graphs?: string[]
  sort?: ReportViewSort
  filter?: string
  mode?: string
}

export interface ReportBlockRef {
  id: string
  block: string
  title?: string
  note?: string
  hidden?: boolean
  view?: ReportBlockView
}

export interface ReportDefinition {
  schema_version: number
  id: string
  name: string
  base_profile: ReportBaseProfile
  /** 'script' is collapsed Transactions; 'transaction' every named-transaction row as recorded (EX5). */
  population: '' | MetricPopulation | 'script'
  /** Custom masthead unit replacing "Performance Engineering" in exports. */
  header_unit?: string
  blocks: ReportBlockRef[]
}

/** A project's saved report template (EX4.3): a definition with its revision. */
export interface ReportTemplate {
  definition: ReportDefinition
  project_id: string
  owner?: string
  revision: number
  created_at: string
  updated_at: string
}

export interface ReportDefinitionsResponse {
  /** The built-in definitions. */
  definitions: ReportDefinition[]
  /** The project's templates, by name. */
  templates?: ReportTemplate[]
  /** How many templates a project keeps. */
  template_limit?: number
  catalog_version: string
}

export interface SnapshotFact { label: string; value: string; tone?: 'neutral' | 'good' | 'warn' | 'bad' }
export interface SnapshotColumn { label: string; numeric?: boolean }
export interface SnapshotTable { figure_id?: string; caption?: string; columns: SnapshotColumn[]; rows: string[][] }

/** One captured chart. The controller uses only the PNG; alt text is required. */
export interface SnapshotFigure {
  id?: string
  title?: string
  alt: string
  width?: number
  height?: number
  png_b64: string
}

export interface BlockSnapshot {
  /** The ReportBlockRef.id the snapshot fills. */
  ref: string
  scope?: string
  captured_at?: string
  facts?: SnapshotFact[]
  tables?: SnapshotTable[]
  figures?: SnapshotFigure[]
  notes?: string[]
}

export interface ComposeRequest {
  definition: ReportDefinition
  snapshots?: BlockSnapshot[]
  time_zone?: string
}

/** The definition caps the compose route enforces (§1.5, EX2). */
export const REPORT_LIMITS = Object.freeze({
  blocks: 40,
  figuresPerRequest: 24,
  figuresPerBlock: 6,
  figurePixelsPerRequest: 16_000_000,
  pngSide: 2000,
  pngBytes: 1 << 20,
  svgBytes: 512 << 10,
  tablesPerBlock: 6,
  tableRows: 200,
  tableColumns: 24,
  cellBytes: 512,
  tableCellsPerRequest: 20_000,
  textBytesPerRequest: 1 << 20,
  factsPerBlock: 24,
  factLabelBytes: 128,
  factValueBytes: 256,
  notesPerBlock: 8,
  noteBytes: 1 << 10,
  scopeBytes: 512,
  titleBytes: 512,
  blockNoteBytes: 4 << 10,
})

/**
 * The page's Filters rail, as the cards it scopes read it: the items selected
 * (the view state's `tx`; empty is every item), the VUsers range and the
 * scenario groups running the selection. `ctx.report` and `ctx.history` are
 * already narrowed by them; a card that fetches its own data (the latency
 * distribution, the samples, the events) sends them with its request.
 */
export interface BlockFilters {
  /** The rail's selected items; empty is every item. */
  selected: readonly string[]
  /** Every item the rail lists for this population (the timeline's lines with nothing selected). */
  all: readonly string[]
  /** The scenario groups running the selection (the page's selectionGroups.groups); empty is every group. */
  groups: readonly string[]
  /** The groups the timeline splits by with nothing selected. */
  allGroups: readonly string[]
  /** The scenario groups running these items (resolveSelectionGroups), for a selection other than the rail's. */
  groupsOf: (names: readonly string[]) => readonly string[]
  /** True when an item represents an auto-captured request (skipped by response-time SLAs). */
  isAutoRequest?: (name: string) => boolean
  /** The rail's name for an item. */
  displayName: (name: string) => string
  vusersMin?: number
  vusersMax?: number
  /** The zoom window as the page hands its event cards (RFC 3339; either may be open). */
  eventWindow?: { from?: string; to?: string }
}

/**
 * Everything the page has already worked out that a block's snapshot reads:
 * the same report, history, KPIs and scoreboard inputs the cards draw, so a
 * captured block says what the page says.
 */
export interface BlockContext extends VerdictPerformanceBlockContext, TimeErrorsBlockContext, SetupBlockContext, BrowserBlockContext {
  testId: string
  /**
   * The page's API services: a block whose card fetches its own data (the
   * latency distribution, the exemplars) asks through the same calls.
   */
  api?: Partial<ApiServices>
  /** The run start, epoch ms (the page's runStartMs); undefined when not recorded. */
  runStartMs?: number
  /**
   * The zero of elapsed time the page's windows count from (its scopeOriginMs:
   * the run start, else the first sample of the unfiltered archive history).
   * Blocks fall back to runStartMs, then the first sample of `history`.
   */
  scopeOriginMs?: number
  /** The page's Run Results timeline axis (the Elapsed / Clock time control). */
  timeAxis?: 'elapsed' | 'clock'
  /** The marks the page's timelines draw (findings, events). */
  timelineAnnotations?: TimelineAnnotation[]
  /** The collapse the page's charts apply (one row per script transaction), unless the reader asked for every recorded row. */
  chartCollapse?: TransactionCollapse
  /** The report's sustained breach periods, epoch ms (the run-shape strip's bands). */
  sustainedBreachWindows?: readonly TimelineBreachWindow<number>[]
  /** The recorded history before the population is applied (load impact, planned and observed load, root cause). */
  recordedHistory?: MetricsHistoryPoint[]
  /** Server report for the active window prior to rail transaction subset stripping (allows block views to resolve items outside the rail). */
  unfilteredReport?: RunArchiveReport | null
  report: RunArchiveReport | null
  /** The merged summary and resource history the timeline draws. */
  history: MetricsHistoryPoint[]
  /** What the history's throughput and error rate count (the page's population). */
  timelineBasis?: TimelineCountBasis
  kpis: ReportKpi[]
  population: MetricPopulation
  populationLabel: string
  /** The population an export asks for: "script" for collapsed Transactions (EX5). Defaults to `population`. */
  exportPopulation?: MetricPopulation | 'script'
  comparisonId?: string
  /** The viewer's IANA time zone. */
  timeZone: string
  startedAt?: string
  goalConfig?: GoalConfig
  showBaseline?: boolean
  baselineId?: string
  slaPoliciesByGroup?: TransactionSlaPolicyMap
  slaResults?: ReadonlyArray<TransactionResponseTimeSLAResult>
  /** The Filters rail (see BlockFilters); undefined outside the page (no filter applies). */
  filters?: BlockFilters
  /**
   * The server slice the page asked for (window, VUsers range, groups).
   * Whether `report` is that slice is the report's own `interval_scope`: until
   * the slice loads (or when it fails) the page shows the whole run.
   */
  intervalScope?: {
    from?: string
    to?: string
    vusersMin?: number
    vusersMax?: number
    vuserGroups?: readonly string[]
  }
  scoreboard: {
    rows: RunArchiveSLARow[]
    actionsStats?: Record<string, RunArchiveActionStats>
    responseTimeSlaResults?: TransactionResponseTimeSLAResult[]
    collapse?: TransactionCollapse
    /** The group parents the scoreboard lists rows under (scoreboardGroups). */
    groups?: readonly ScoreboardGroup[]
  }
}

/** A catalog card id. */
export type CardBlockId = Extract<ReportBlockId, `card.${string}`>

export interface SnapshotOptions {
  /** Aborts a capture in progress. */
  signal?: AbortSignal
  /** The decoded pixels the block's figures may still use (the request's budget). */
  pixelBudget?: number
}

/**
 * How one dashboard card is captured into a report. `V` is the card's view as
 * the page holds it (the shared ReportViewState keys it uses); the definition
 * stores it as a ReportBlockView through toDefinitionView / fromDefinitionView.
 */
export interface ReportBlock<V extends object = object> {
  id: CardBlockId
  /** The view a block starts with when nothing was chosen. */
  defaultView: V
  /** This block's keys of a view the page held (the page's whole ReportViewState, say). */
  pickView(raw: object | undefined): V
  /** The definition's view for this view; undefined is the default view. */
  toDefinitionView(view: V, ctx?: BlockContext): ReportBlockView | undefined
  /** The page's view for a definition's view; unknown values are dropped. */
  fromDefinitionView(view: ReportBlockView | undefined): V
  /** Whether the run has anything for this card (the "Add to report" control hides otherwise). */
  available(ctx: BlockContext): boolean
  /**
   * The block's snapshot. A block with a Stage is captured from it: `host` is
   * the off-screen stage the Stage was mounted in. A block without one is
   * built from the context alone and is given no host.
   */
  snapshot(ctx: BlockContext, view: V, host: HTMLElement | null, options?: SnapshotOptions): Promise<Omit<BlockSnapshot, 'ref'>>
  /**
   * Loads the card as drawn at the stage width, animation off; only blocks
   * with figures have one. The builder awaits it before mounting the stage,
   * so a chunk that fails to load fails that block at once (no Suspense).
   */
  loadStage?: () => Promise<{ default: ComponentType<{ ctx: BlockContext; view: V }> }>
}

/** The catalog view keys a view of this block may set. */
export type BlockViewKeys = readonly ReportBlockViewKey[]
