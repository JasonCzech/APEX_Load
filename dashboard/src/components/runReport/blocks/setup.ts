import type { TestSummary } from '../../../types'
import { formatGroupInitialization } from '../../testExecutionScenarioModel'
import { executionFacts, recordedNumber } from '../executionPresentation'
import { scriptRevisionText } from '../runSetupModel'
import { finishSnapshot, snapshotFact, snapshotTable, truncationNote } from './stageCapture'
import type { BlockContext, BlockSnapshot, ReportBlock } from './types'

/**
 * The Setup section's run facts and "Groups and configuration" panel
 * (card.setup, RunExecutionFacts and RunExecutionDetails): the execution
 * facts, each group's script, VUsers and run configuration, and the
 * continue-on-error policy, in the panel's words. No figure: tables only.
 */
export type SetupBlockView = Record<string, never>

export async function snapshotSetup(ctx: BlockContext): Promise<Omit<BlockSnapshot, 'ref'>> {
  if (!ctx.test) throw new Error('The test setup needs the run\'s record.')
  const test: TestSummary = ctx.test
  const manifest = ctx.manifest
  const run = executionFacts(test, ctx.report, manifest)
  const facts = [
    snapshotFact('Configured duration', run.duration || 'Not recorded'),
    snapshotFact('Lifecycle elapsed', run.lifecycleElapsed),
    ...(ctx.report ? [snapshotFact('Archived evidence elapsed', run.elapsed)] : []),
    snapshotFact('Configured VUsers', recordedNumber(run.vusers)),
    snapshotFact('Observed peak VUsers', run.peak),
    snapshotFact('Configuration provenance', run.immutable ? 'Preserved (immutable)' : 'Mutable / unverified'),
    ...(test.scenario_id ? [snapshotFact('Scenario', test.scenario_id)] : []),
  ]
  const notes: string[] = [
    run.immutable ? 'Configuration preserved in the immutable run manifest.' : 'Configuration from the retained test record. It may reflect later changes; the original plan is unverified.',
  ]
  if (!run.groups.length) notes.push('No group configuration was retained.')

  const groups = snapshotTable(
    [{ label: 'Group' }, { label: 'Script' }, { label: 'Configured VUsers', numeric: true }, { label: 'Protocol' }, { label: 'Ramp up' }, { label: 'Initialization' }, { label: 'Script revision' }],
    run.groups.map(group => {
      const script = manifest?.scripts?.find(item => item.group_name === group.name)
      return [
        group.name || 'Unnamed group',
        group.script_name || group.script_id || 'Not recorded',
        recordedNumber(group.vusers),
        script?.protocol || group.protocol || 'Not recorded',
        group.ramp_up || 'Not recorded',
        formatGroupInitialization(group.initialization) ?? 'Not recorded',
        scriptRevisionText(script),
      ]
    }),
    { caption: 'Groups and configuration' },
  )
  if (groups.truncated) notes.push(truncationNote(groups.table?.rows.length ?? 0, groups.truncated))

  const policy = manifest?.continue_on_error
  if (policy) {
    facts.push(snapshotFact('Continue on error', `${policy.scenario_value ? 'Enabled' : 'Disabled'} (${policy.scenario_explicit ? 'set in the scenario settings' : 'scenario default'})`))
    if (!policy.conflicts?.length) notes.push('Continue on error: every group matches the scenario policy.')
  }
  const conflicts = snapshotTable(
    [{ label: 'Group' }, { label: 'Script' }, { label: 'Runs with' }, { label: 'Set by' }],
    (policy?.conflicts ?? []).map(conflict => [
      conflict.group_name,
      conflict.script_name || conflict.script_id || 'Not recorded',
      conflict.effective ? 'Enabled' : 'Disabled',
      conflict.source === 'script' ? 'Script runtime settings' : 'Group runtime settings',
    ]),
    { caption: 'Continue on error: groups that differ from the scenario policy' },
  )
  for (const warning of manifest?.warnings ?? []) notes.push(`Data quality: ${warning}`)

  return finishSnapshot({
    scope: 'Run configuration',
    facts,
    tables: [groups.table, conflicts.table],
    notes,
  })
}

export const setupBlock: ReportBlock<SetupBlockView> = {
  id: 'card.setup',
  defaultView: {},
  pickView: () => ({}),
  toDefinitionView: () => undefined,
  fromDefinitionView: () => ({}),
  // The run's record is always there once the page has the run.
  available: ctx => Boolean(ctx.test),
  snapshot: ctx => snapshotSetup(ctx),
}
