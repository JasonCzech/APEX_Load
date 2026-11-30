import { useEffect, useState } from 'react'
import { useSystemApi } from '../hooks/api/useSystemApi'
import { ScenarioDraft } from '../types'
import { type ScriptConfig } from '../types/scripts'
import RuntimeSettingsGroupEditor from './RuntimeSettingsGroupEditor'
import type { TransactionSlaMemberGroupInfo } from './runtimeTabs/TransactionSlaOverrideTab'
import { ALL_RUNTIME_SECTION_PROTOCOLS } from './runtimeSettingsModel'

type RuntimeSettingsState = ScenarioDraft['runtimeSettings']

interface Props {
  draftScope?: string
  runtimeSettings: RuntimeSettingsState
  /** Engine defaults from /api/v1/dsl/config-defaults; fetched on mount when omitted. */
  engineDefaults?: ScriptConfig
  /** Protocols of the groups already added to the test, so protocol-gated
   *  sections (HTTP transport, Web/HTTP, Java Env, Browser) stay editable when
   *  at least one group can use them. Empty/omitted shows every section,
   *  SOAP and the native protocol sections included, so the operator can stage
   *  overrides before adding a group. */
  groupProtocols?: Array<string | undefined>
  memberGroups?: readonly TransactionSlaMemberGroupInfo[]
  legacyScenarioBlanketMs?: number
  onValidationChange?: (error: string | null) => void
  onReplaceRuntimeSettings: (next: RuntimeSettingsState) => void
}

/**
 * The test's "Runtime settings overrides" for the Create Test modal. This is
 * the same editor used for per-group overrides in the scenario Run Settings —
 * one component, three surfaces — mounted against the single test-wide
 * settings object.
 */
export default function CreateTestRuntimeOverrides({ draftScope, runtimeSettings, engineDefaults, groupProtocols, memberGroups, legacyScenarioBlanketMs, onValidationChange, onReplaceRuntimeSettings }: Props) {
  const { getConfigDefaults } = useSystemApi()
  const [fetchedEngineDefaults, setFetchedEngineDefaults] = useState<ScriptConfig | undefined>(undefined)

  useEffect(() => {
    if (engineDefaults !== undefined) return
    let cancelled = false
    getConfigDefaults()
      .then(res => {
        if (!cancelled) setFetchedEngineDefaults(res.config)
      })
      .catch(() => {})
    return () => {
      cancelled = true
    }
  }, [engineDefaults, getConfigDefaults])

  const protocols = (groupProtocols || []).filter((protocol): protocol is string => Boolean(protocol && protocol.trim()))
  return (
    <RuntimeSettingsGroupEditor
      draftScope={draftScope}
      title="Runtime settings overrides"
      description="Test overrides apply to every group in this test. Unset fields inherit each group's script defaults."
      overrideLabel="Test override"
      hideApplyPanel
      groups={[{ name: 'Test overrides', scriptId: 'test-overrides' }]}
      focusedIndex={0}
      onFocusChange={() => {}}
      overrides={[runtimeSettings]}
      engineDefaults={engineDefaults ?? fetchedEngineDefaults}
      memberGroups={memberGroups}
      legacyScenarioBlanketMs={legacyScenarioBlanketMs}
      onChange={(_, next) => onReplaceRuntimeSettings(next ?? { log_level: '', auto_transactions: '' })}
      onApplyToGroups={() => {}}
      onValidationChange={onValidationChange}
      applicableProtocols={protocols.length > 0 ? protocols : ALL_RUNTIME_SECTION_PROTOCOLS}
    />
  )
}
