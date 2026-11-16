import { useState, type ReactNode } from 'react'
import type { ScriptDefinition } from '../types/scripts'
import { effectiveThinkTimeLabel, runtimeStopConditions } from './runtimeWorkspaceModel'
import { formatPacingTiming } from './runtimeTiming'
import { debugThinkTimeLabel } from './debugRunConfigurationModel'
import { sessionOverrideCount, type DebugSessionOverrideDraft } from './debugSessionOverrides'
import {
  collectActionThinkTimeEntries,
  type ActionThinkTimeEntry,
  type ScriptStepPhase,
} from './runtimeThinkTimeModel'

export interface DebugRuntimeContext { ignoreThinkTime: boolean; logLevel: string; breakOnFailure: boolean; runtimeOverrides?: DebugSessionOverrideDraft }
export type { ActionThinkTimeEntry, ScriptStepPhase }

export function RuntimeContextSummary({ script, debug, readOnly = false, children }: { script: ScriptDefinition; debug?: DebugRuntimeContext; readOnly?: boolean; children?: ReactNode }) {
  const [scope, setScope] = useState<'script' | 'debug'>('script')
  const isDebug = scope === 'debug' && debug
  const sessionOverrides = sessionOverrideCount(debug?.runtimeOverrides)
  const { active } = collectActionThinkTimeEntries(script)
  return <div className="runtime-effective-summary" role="region" aria-label="Effective runtime context">
    <div className="runtime-context-toolbar">
      <strong>{readOnly ? 'Viewing: Script defaults' : 'Editing: Script defaults'}</strong>
      {debug && <label>Preview<select aria-label="Runtime preview context" value={scope} onChange={event => setScope(event.target.value as 'script' | 'debug')}><option value="script">Script defaults</option><option value="debug">Current Debug options</option></select></label>}
      {children}
      {/* Context details share the toolbar row, so the editing context takes one line above the fields; opened, its body takes the full width. */}
      <details className="runtime-context-details">
      <summary>Context details{active.length > 0 ? ` · ${active.length} ${active.length === 1 ? 'action overrides' : 'actions override'} think time` : ''}{isDebug && debug.ignoreThinkTime ? ' · Debug skips think time' : ''}</summary>
      {isDebug ? <>
        <p><strong>{debug.ignoreThinkTime ? 'No think-time delay — overridden for Debug' : debugThinkTimeLabel({ session: debug.runtimeOverrides, script: script.config }, false)}</strong> · Debug capture: {debug.logLevel} · {debug.breakOnFailure ? 'Break on failure' : 'Do not break on failure'}.</p>
        <p>Replay executes one VUser through init, actions, and teardown. Load-test pacing, arrival rate, and iteration budgets do not schedule this replay. {sessionOverrides > 0 ? `${sessionOverrides} session ${sessionOverrides === 1 ? 'override applies' : 'overrides apply'} over the script settings (see Debug options).` : 'Script error handling and protocol settings still apply.'} {readOnly ? 'Settings below show the script defaults; Debug options change this replay.' : 'Editors below change script defaults; Debug options change this replay context.'}</p>
      </> : <>
        <p>{effectiveThinkTimeLabel(script.config)} · {formatPacingTiming(script.config.pacing) || 'No pacing delay'}.</p>
        <p>Stop at the first applicable limit: {runtimeStopConditions(script.config).join(' · ')}.</p>
        <p>No scenario or run is selected here. Their runtime editors show resolved overrides. Values below edit the script defaults.</p>
      </>}
      <p>Think time applies after actions with &ldquo;Apply think time after this action&rdquo; turned on; pacing schedules iterations. Action-local think-time settings may override script timing{(isDebug && debug.ignoreThinkTime) ? ', but Debug currently skips all think-time delays' : ''}.</p>
      </details>
    </div>
  </div>
}
