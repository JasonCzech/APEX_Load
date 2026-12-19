import type { GoalCalibrationConfig, GoalCalibrationProgress, GoalConfig, GoalGroupCalibration } from '../types/goals'

/** Whether a goal config asks for calibration before load. */
export function goalCalibrationEnabled(goalConfig?: GoalConfig): boolean {
  const calibration = goalConfig?.calibration
  return Boolean(calibration && calibration.pre_run_mode !== 'disabled')
}

/** The headroom a run fits the cycle with when the author sets none. */
export const DEFAULT_GOAL_CALIBRATION_HEADROOM_PCT = 25
export const MAX_GOAL_CALIBRATION_HEADROOM_PCT = 200

function keepsCalibrationSettings(calibration?: GoalCalibrationConfig): boolean {
  if (!calibration) return false
  return (calibration.groups !== undefined && Object.keys(calibration.groups).length > 0)
    || calibration.headroom_pct !== undefined
    || calibration.apply_cycle_pacing !== undefined
}

/**
 * The goal config with calibration turned on or off. Turning it off keeps
 * stored receipts and settings (as disabled) so turning it back on can reuse
 * them; turning it on keeps a mode already chosen (always), else auto.
 */
export function withGoalCalibration(goalConfig: GoalConfig | undefined, enabled: boolean): GoalConfig {
  const current = goalConfig?.calibration
  let calibration: GoalCalibrationConfig | undefined
  if (enabled) calibration = { ...current, pre_run_mode: current?.pre_run_mode === 'always' ? 'always' : 'auto' }
  else if (keepsCalibrationSettings(current)) calibration = { ...current, pre_run_mode: 'disabled' }
  const next: GoalConfig = { ...goalConfig }
  if (calibration) next.calibration = calibration
  else delete next.calibration
  return next
}

/**
 * The goal config a traffic profile starts a scenario with. The first TPS
 * profile a scenario is given turns calibration on: its targets can move
 * every few seconds, and a calibrated cycle is what lets VUsers be sized
 * ahead of each change. A config that already says, and a scenario that
 * already had a TPS profile (its author has seen the box), are left alone.
 */
export function trafficProfileGoalConfig(goalConfig: GoalConfig, runtimeTarget: string | undefined, hadTpsProfile: boolean): GoalConfig {
  if (runtimeTarget !== 'tps' || hadTpsProfile || goalConfig.calibration) return goalConfig
  return withGoalCalibration(goalConfig, true)
}

/**
 * A run's own choice of calibration over its scenario's: undefined when the
 * choice is the scenario's setting, so nothing is sent for it.
 */
export function goalCalibrationRunOverride(goalConfig: GoalConfig | undefined, choice: boolean | undefined): boolean | undefined {
  return choice === undefined || choice === goalCalibrationEnabled(goalConfig) ? undefined : choice
}

/** A headroom percent clamped to what the controller accepts; undefined when not a number. */
export function normalizeGoalCalibrationHeadroom(value: unknown): number | undefined {
  if (typeof value !== 'number' || !Number.isFinite(value)) return undefined
  return Math.min(MAX_GOAL_CALIBRATION_HEADROOM_PCT, Math.max(0, value))
}

/** The headroom percent a run uses for this config. */
export function goalCalibrationHeadroom(goalConfig?: GoalConfig): number {
  return normalizeGoalCalibrationHeadroom(goalConfig?.calibration?.headroom_pct) ?? DEFAULT_GOAL_CALIBRATION_HEADROOM_PCT
}

/** Whether a run applies the calibrated cycle as pacing (unset means yes). */
export function goalCalibrationAppliesPacing(goalConfig?: GoalConfig): boolean {
  return goalConfig?.calibration?.apply_cycle_pacing !== false
}

/**
 * The goal config with calibration's headroom or pacing switch changed. It
 * never turns calibration on: a config without calibration keeps it off.
 */
export function withGoalCalibrationSettings(goalConfig: GoalConfig | undefined, settings: { headroom_pct?: number | null; apply_cycle_pacing?: boolean }): GoalConfig {
  const calibration: GoalCalibrationConfig = { ...(goalConfig?.calibration ?? { pre_run_mode: 'disabled' }) }
  if ('headroom_pct' in settings) {
    const headroom = normalizeGoalCalibrationHeadroom(settings.headroom_pct)
    if (headroom === undefined) delete calibration.headroom_pct
    else calibration.headroom_pct = headroom
  }
  if ('apply_cycle_pacing' in settings) {
    // Unset means on; store only the author's choice to turn it off.
    if (settings.apply_cycle_pacing === false) calibration.apply_cycle_pacing = false
    else delete calibration.apply_cycle_pacing
  }
  return { ...goalConfig, calibration }
}

/**
 * The goal config with a group's receipt stored, so the scenario's runs can
 * reuse it. A receipt never changes whether calibration is on: the author
 * turns it on by asking for the probe, and may turn it off again.
 */
export function withGoalCalibrationReceipt(goalConfig: GoalConfig | undefined, group: string, receipt: GoalGroupCalibration): GoalConfig {
  const current = goalConfig?.calibration
  return {
    ...goalConfig,
    calibration: {
      ...(current ?? { pre_run_mode: 'disabled' }),
      groups: { ...current?.groups, [group]: receipt },
    },
  }
}

/**
 * What to tell the author when a worksheet probe request fails. A 503 means
 * the controller is already running as many probes as it allows.
 */
export function goalCalibrationProbeErrorMessage(error: unknown): string {
  const status = typeof error === 'object' && error !== null && 'status' in error ? (error as { status?: unknown }).status : undefined
  if (status === 503) return 'The controller is busy with other calibration probes. Try again shortly.'
  return error instanceof Error ? error.message : String(error)
}

export interface GoalCalibrationBounds {
  min: number
  max: number
  /** The groups whose receipts suggested bounds. */
  groups: string[]
  /** Calibrated groups without suggested bounds (an older receipt). */
  missing: string[]
}

/**
 * The VUser guardrails the receipts suggest for the run: each group's
 * suggested bounds, summed. Only the named groups count when given, so
 * receipts of removed groups do not. Undefined when none suggests bounds.
 */
export function goalCalibrationRecommendedBounds(goalConfig?: GoalConfig, groupNames?: readonly string[]): GoalCalibrationBounds | undefined {
  const receipts = Object.values(goalConfig?.calibration?.groups ?? {})
    .filter(receipt => !receipt.deferred && (!groupNames || groupNames.includes(receipt.group)))
  const bounded = receipts.filter(receipt => (receipt.recommended_min_vusers ?? 0) > 0 && (receipt.recommended_max_vusers ?? 0) > 0)
  if (bounded.length === 0) return undefined
  const min = bounded.reduce((sum, receipt) => sum + (receipt.recommended_min_vusers ?? 0), 0)
  const max = bounded.reduce((sum, receipt) => sum + (receipt.recommended_max_vusers ?? 0), 0)
  return {
    min,
    max: Math.max(min, max),
    groups: bounded.map(receipt => receipt.group).sort(),
    missing: receipts.filter(receipt => !bounded.includes(receipt)).map(receipt => receipt.group).sort(),
  }
}

/** What a group's stored receipt is compared with: the goal the worksheet shows now. */
export interface GoalCalibrationCurrentGroup {
  name: string
  peakTps: number
  /** The group's share of the run's VUser limit (unset or 0: no limit). */
  maxVUsers?: number
}

/**
 * Whether a receipt's fit holds under a group's share of max VUsers, as the
 * controller decides (goalCalibrationReceiptShareFits): the share it was
 * fitted to, or, when that share did not shorten the cycle at all, any share
 * (0: no limit) that carries the same cycle. Whether it shortened the cycle
 * is worked out from the receipt's own measurements, as the fit does: the
 * constants are the controller's (baseline 2.5 x the unloaded iteration,
 * 250 ms minimum cycle, 12% VUser reserve).
 */
function goalCalibrationReceiptShareFits(receipt: GoalGroupCalibration, maxVUsers: number): boolean {
  if ((receipt.max_vusers ?? 0) === maxVUsers) return true
  const peakTps = receipt.peak_tps ?? 0
  if (!(receipt.projected_peak_iter_ms > 0) || !(receipt.step1_iter_ms > 0) || !(receipt.transactions_per_iter > 0) || !(peakTps > 0)) return false
  const headroom = receipt.headroom_pct ?? DEFAULT_GOAL_CALIBRATION_HEADROOM_PCT
  const freeCycleMs = Math.max(Math.ceil((1 + headroom / 100) * receipt.projected_peak_iter_ms), Math.ceil(2.5 * receipt.step1_iter_ms), 250)
  if (receipt.calibrated_cycle_ms < freeCycleMs) return false
  return maxVUsers === 0 || freeCycleMs <= maxVUsers * receipt.transactions_per_iter * 1000 / (peakTps * 1.12)
}

/**
 * Why a stored receipt no longer matches the goal being edited, in words for
 * the author: the peak target moved by more than 1% (the controller's own
 * tolerance), the group's share of max VUsers no longer fits it, or the headroom
 * changed. Empty when it still matches. A script change is not seen here:
 * only the controller can compare the script with the one that was measured.
 */
export function goalCalibrationReceiptChanges(receipt: GoalGroupCalibration, group: GoalCalibrationCurrentGroup, headroomPct: number): string[] {
  if (receipt.deferred) return []
  const changes: string[] = []
  const peak = receipt.peak_tps ?? 0
  if (group.peakTps > 0 && (!(peak > 0) || Math.abs(peak - group.peakTps) > 0.01 * group.peakTps)) changes.push('target')
  if (!goalCalibrationReceiptShareFits(receipt, group.maxVUsers ?? 0)) changes.push('max VUsers')
  // A receipt from before headroom was recorded was fitted with the default.
  if (Math.abs((receipt.headroom_pct ?? DEFAULT_GOAL_CALIBRATION_HEADROOM_PCT) - headroomPct) > 1e-9) changes.push('headroom')
  return changes
}

/**
 * What changed for each current group whose stored receipt no longer matches
 * the goal, keyed by group name; groups whose receipt still matches are left
 * out. Shares of max VUsers are split as the editor's probe splits them.
 */
export function goalCalibrationOutOfDateChanges(goalConfig: GoalConfig | undefined, groups: readonly { name: string; scriptId: string; peakTps: number }[]): Map<string, string[]> {
  // A Map: a group may be named like an Object property ("constructor").
  const found = new Map<string, string[]>()
  const receipts = Object.values(goalConfig?.calibration?.groups ?? {})
  if (receipts.length === 0) return found
  const probeable = groups.filter(group => group.scriptId.trim() && group.peakTps > 0)
  const shares = goalCalibrationProbeShares(probeable.map(group => group.peakTps), goalConfig?.max_vusers)
  const headroom = goalCalibrationHeadroom(goalConfig)
  probeable.forEach((group, index) => {
    const receipt = receipts.find(candidate => candidate.group === group.name)
    if (!receipt) return
    const changes = goalCalibrationReceiptChanges(receipt, { name: group.name, peakTps: group.peakTps, maxVUsers: shares[index] }, headroom)
    if (changes.length > 0) found.set(group.name, changes)
  })
  return found
}

/** Each out-of-date group's note for the worksheet's receipt table, keyed by group name. */
export function goalCalibrationOutOfDateNotes(goalConfig: GoalConfig | undefined, groups: readonly { name: string; scriptId: string; peakTps: number }[]): Map<string, string> {
  const notes = new Map<string, string>()
  goalCalibrationOutOfDateChanges(goalConfig, groups).forEach((changes, name) => {
    const list = changes.length > 1 ? `${changes.slice(0, -1).join(', ')} and ${changes[changes.length - 1]}` : changes[0]
    notes.set(name, `Out of date: the ${list} changed since this was measured. The next run measures again before load starts.`)
  })
  return notes
}

/**
 * The groups whose receipt would stop fitting if max VUsers were set to
 * `maxVUsers`: the next run would probe them again with real traffic.
 */
export function goalCalibrationGroupsRemeasuredAt(goalConfig: GoalConfig | undefined, groups: readonly { name: string; scriptId: string; peakTps: number }[], maxVUsers: number): string[] {
  const changes = goalCalibrationOutOfDateChanges({ ...goalConfig, max_vusers: maxVUsers }, groups)
  return [...changes].filter(([, changed]) => changed.includes('max VUsers')).map(([name]) => name)
}

function ms(value?: number): string {
  if (value === undefined || !Number.isFinite(value) || value <= 0) return '—'
  return value >= 1000 ? `${(value / 1000).toFixed(2)} s` : `${Math.round(value)} ms`
}

function count(value?: number): string {
  return value !== undefined && Number.isFinite(value) && value > 0 ? Math.round(value).toLocaleString() : '—'
}

function tps(value?: number): string {
  return value !== undefined && Number.isFinite(value) && value > 0 ? `${value.toFixed(1)} TPS` : '—'
}

function step(rate?: number, iteration?: number, art?: number): string {
  if (!(rate && rate > 0) && !(iteration && iteration > 0)) return '—'
  const parts = [tps(rate), `${ms(iteration)} iteration`]
  if (art && art > 0) parts.push(`${ms(art)} response time`)
  return parts.join(' · ')
}

function growth(from?: number, to?: number): string {
  if (!from || !to || from <= 0 || to <= 0) return '—'
  const change = Math.round(((to - from) / from) * 100)
  return `${ms(from)} → ${ms(to)} (${change >= 0 ? '+' : ''}${change}%)`
}

/** Where a table of receipts is shown: the scenario editor or a run's report. */
export type GoalCalibrationTableContext = 'worksheet' | 'run'

export interface GoalCalibrationTableColumn {
  group: string
  status: 'calibrated' | 'deferred'
  /** Where it was measured, when the receipt says. */
  measuredBy?: string
  /** Warnings and reasons to read with the figures. */
  notes: string[]
  /** Why the receipt no longer matches the goal being edited (the worksheet), when it does not. */
  outOfDate?: string
}

export interface GoalCalibrationTableRow {
  label: string
  cells: string[]
}

export interface GoalCalibrationTable {
  columns: GoalCalibrationTableColumn[]
  rows: GoalCalibrationTableRow[]
}

interface Measure {
  label: string
  value: (receipt: GoalGroupCalibration) => string
  /** Figures that describe one run, not the receipt. */
  runOnly?: boolean
}

const MEASURES: Measure[] = [
  { label: 'Transactions per iteration', value: receipt => receipt.transactions_per_iter > 0 ? receipt.transactions_per_iter.toFixed(2) : '—' },
  { label: 'Warm-up iteration', value: receipt => ms(receipt.warmup_iter_ms) },
  { label: 'Step 1', value: receipt => step(receipt.step1_tps, receipt.step1_iter_ms, receipt.step1_art_ms) },
  { label: 'Step 2', value: receipt => step(receipt.step2_tps, receipt.step2_iter_ms, receipt.step2_art_ms) },
  { label: 'Iteration time, step 1 to step 2', value: receipt => growth(receipt.step1_iter_ms, receipt.step2_iter_ms) },
  { label: 'Latency slope', value: receipt => receipt.latency_slope_ms_per_tps !== undefined && receipt.latency_slope_ms_per_tps > 0 ? `${receipt.latency_slope_ms_per_tps.toFixed(2)} ms per TPS` : '—' },
  { label: 'Projected iteration at peak', value: receipt => receipt.peak_tps && receipt.projected_peak_iter_ms > 0 ? `${ms(receipt.projected_peak_iter_ms)} at ${tps(receipt.peak_tps)}` : ms(receipt.projected_peak_iter_ms) },
  { label: 'Headroom', value: receipt => receipt.headroom_pct !== undefined ? `${receipt.headroom_pct}%` : '—' },
  { label: 'Calibrated cycle', value: receipt => ms(receipt.calibrated_cycle_ms) },
  { label: 'Think-time cushion', value: receipt => ms(receipt.baseline_think_cushion_ms) },
  { label: 'Recommended peak VUsers', value: receipt => count(receipt.recommended_peak_vusers) },
  { label: 'Recommended starting VUsers', value: receipt => count(receipt.recommended_start_vusers) },
  { label: 'Recommended VUser bounds', value: receipt => receipt.recommended_min_vusers && receipt.recommended_max_vusers ? `${count(receipt.recommended_min_vusers)}–${count(receipt.recommended_max_vusers)}` : '—' },
  { label: 'Starting VUsers applied', runOnly: true, value: receipt => count(receipt.applied_start_vusers) },
  {
    label: 'Pacing',
    runOnly: true,
    value: receipt => receipt.pacing_applied
      ? (receipt.applied_cycle_ms && receipt.applied_cycle_ms !== receipt.calibrated_cycle_ms ? `Applied at ${ms(receipt.applied_cycle_ms)}` : 'Applied')
      : 'Not applied',
  },
]

function measuredByLabel(receipt: GoalGroupCalibration): string | undefined {
  if (receipt.measured_by === 'editor') return 'Measured in the scenario editor'
  if (receipt.measured_by === 'run') return 'Measured by a run before load started'
  return undefined
}

function receiptNotes(receipt: GoalGroupCalibration, context: GoalCalibrationTableContext): string[] {
  if (receipt.deferred) return [receipt.deferred_reason ? `Not calibrated: ${receipt.deferred_reason}.` : 'Not calibrated.']
  return [
    receipt.capacity_limited ? 'Capacity limited: max VUsers forced a cycle shorter than the projected iteration, so pacing cannot absorb rising latency.' : '',
    context === 'run' && receipt.pacing_applied && receipt.pacing_note ? `Cycle ${receipt.pacing_note}.` : '',
    context === 'run' && !receipt.pacing_applied && receipt.pacing_skipped_reason ? `Pacing not applied: ${receipt.pacing_skipped_reason}.` : '',
  ].filter(Boolean)
}

/**
 * A goal config's calibration receipts as a table with one column per group
 * and one row per measure. Rows no receipt has a figure for are left out;
 * figures that describe a run are left out of the editor's table.
 */
export function goalCalibrationTable(goalConfig: GoalConfig | undefined, context: GoalCalibrationTableContext, groupNames?: readonly string[], outOfDate?: ReadonlyMap<string, string>): GoalCalibrationTable {
  const receipts = Object.values(goalConfig?.calibration?.groups ?? {})
    .filter(receipt => !groupNames || groupNames.includes(receipt.group))
    .sort((a, b) => a.group.localeCompare(b.group))
  const columns = receipts.map(receipt => ({
    group: receipt.group,
    status: receipt.deferred ? 'deferred' as const : 'calibrated' as const,
    measuredBy: measuredByLabel(receipt),
    notes: receiptNotes(receipt, context),
    ...(outOfDate?.has(receipt.group) ? { outOfDate: outOfDate.get(receipt.group) } : {}),
  }))
  const rows = MEASURES
    .filter(measure => context === 'run' || !measure.runOnly)
    .map(measure => ({ label: measure.label, cells: receipts.map(receipt => receipt.deferred ? '—' : measure.value(receipt)) }))
    .filter(row => row.cells.some(cell => cell !== '—'))
  return { columns, rows }
}

const GOAL_CALIBRATION_PROGRESS_STATES = new Set(['warming', 'probing', 'reused', 'calibrated', 'deferred'])

/** The calibration progress a WebSocket message carries, if it is one. */
export function goalCalibrationProgressFromMessage(message: { type: string; data?: unknown }): GoalCalibrationProgress | undefined {
  if (message.type !== 'goal_calibration_progress' || !message.data || typeof message.data !== 'object') return undefined
  const data = message.data as Partial<GoalCalibrationProgress>
  if (typeof data.group !== 'string' || typeof data.index !== 'number' || typeof data.groups !== 'number') return undefined
  if (typeof data.state !== 'string' || !GOAL_CALIBRATION_PROGRESS_STATES.has(data.state)) return undefined
  return data as GoalCalibrationProgress
}

/** How far a progress report is within its group: warm-up, step 1, step 2, then done. */
function goalCalibrationProgressRank(progress: GoalCalibrationProgress): number {
  if (progress.state === 'warming') return 0
  if (progress.state === 'probing') return Math.max(1, progress.step ?? 1)
  // reused, calibrated, deferred: the group is finished.
  return 10
}

/**
 * The later of the WebSocket's last calibration progress and the one the
 * polled run record carries. Either can be behind: a page that misses a
 * message keeps an old step, and a poll can predate the last message. The
 * later one is further along: a later group, else a later step of the same
 * group. When they tie, the WebSocket's is kept.
 */
export function latestGoalCalibrationProgress<S extends GoalCalibrationProgress, P extends GoalCalibrationProgress>(streamed: S | undefined, polled: P | undefined): S | P | undefined {
  if (!streamed || !polled) return streamed ?? polled
  if (polled.index !== streamed.index) return polled.index > streamed.index ? polled : streamed
  return goalCalibrationProgressRank(polled) > goalCalibrationProgressRank(streamed) ? polled : streamed
}

/** One line for the Command Center status while a run calibrates. */
export function goalCalibrationProgressLabel(progress: GoalCalibrationProgress): string {
  const which = progress.groups > 1 ? ` (group ${progress.index} of ${progress.groups})` : ''
  switch (progress.state) {
    case 'probing': {
      const rate = progress.step_tps ? ` at ${progress.step_tps.toFixed(1)} TPS` : ''
      const vusers = progress.step_vusers ? ` with ${progress.step_vusers} VUser${progress.step_vusers === 1 ? '' : 's'}` : ''
      const length = progress.step_seconds ? ` for about ${progress.step_seconds} s` : ''
      return `Calibrating ${progress.group}${which}: step ${progress.step ?? 1} of 2${rate}${vusers}${length}. Load starts when calibration finishes.`
    }
    case 'warming':
      return `Calibrating ${progress.group}${which}: one warm-up iteration before step 1. Load starts when calibration finishes.`
    case 'reused':
      return `Calibration: reusing ${progress.group}'s earlier receipt${which}.`
    case 'deferred':
      return `Calibration skipped ${progress.group}${which}${progress.detail ? `: ${progress.detail}` : ''}. It runs uncalibrated.`
    default:
      return `Calibrated ${progress.group}${which}.`
  }
}

/**
 * Each group's share of the run's VUser limit, by peak target, as the
 * controller splits it (undefined: no limit).
 */
export function goalCalibrationProbeShares(peaks: number[], maxVUsers?: number): Array<number | undefined> {
  const total = peaks.reduce((sum, peak) => sum + (peak > 0 ? peak : 0), 0)
  if (!maxVUsers || maxVUsers <= 0 || total <= 0) return peaks.map(() => undefined)
  return peaks.map(peak => Math.max(1, Math.floor(maxVUsers * (peak > 0 ? peak : 0) / total)))
}

// goalCalibrationGroupName is the name a run gives a group, which keys its
// calibration receipt: the group's own name, else its script's name, with
// "(#n)" when the scenario has more than one group (group_inputs.go,
// effectiveGroupName).
export function goalCalibrationGroupName(explicit: string | undefined, scriptName: string | undefined, index: number, total: number): string {
  const name = (explicit || '').trim()
  if (name) return name
  const base = scriptName || ''
  return total > 1 ? `${base} (#${index + 1})` : base
}
