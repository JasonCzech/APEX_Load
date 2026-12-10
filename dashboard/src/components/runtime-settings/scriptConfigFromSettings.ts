import type { PartialRuntimeSettingsOverride, RuntimeSettingsOverride } from '../../types/runtimeSettings'
import type { ScriptConfig } from '../../types/scripts'
import { RUNTIME_PROTOCOL_OVERRIDE_SECTIONS } from '../runtimeSettingsModel'

/** Rebuild a partial ScriptConfig from the masked base-script settings projection
 *  (a run group's script_settings) so a view can show the script layer it inherits. */
// runtime-settings-projection-begin (script_settings is a settings view, not an override row)
export function scriptConfigFromSettings(settings?: RuntimeSettingsOverride): ScriptConfig | undefined {
  if (!settings) return undefined
  // SOAP and the native protocol sections share their ScriptConfig key, so they
  // are carried by name: a section the backend projects is never lost here.
  const record = settings as PartialRuntimeSettingsOverride
  const protocolSections: Record<string, unknown> = {}
  for (const section of ['soap', ...RUNTIME_PROTOCOL_OVERRIDE_SECTIONS] as const) {
    const value = record[section]
    if (value !== undefined && value !== null) protocolSections[section] = structuredClone(value)
  }
  return {
    base_url: settings.base_url || '',
    ...(settings.pacing ? { pacing: settings.pacing } : {}),
    ...(settings.think_time ? { think_time: settings.think_time } : {}),
    ...(settings.error_handling ? { error_handling: settings.error_handling } : {}),
    ...(settings.transaction_sla ? { transaction_sla: structuredClone(settings.transaction_sla) } : {}),
    ...(settings.log ? { log: settings.log } : {}),
    ...(settings.run_logic ? { run_logic: settings.run_logic } : {}),
    ...(settings.http ? { http: settings.http } : {}),
    ...(settings.results !== undefined ? { results: structuredClone(settings.results) } : {}),
    ...(settings.websocket !== undefined ? { websocket: structuredClone(settings.websocket) } : {}),
    ...(settings.web_runtime ? { web_runtime: settings.web_runtime } : {}),
    ...(settings.browser_config ? { browser: settings.browser_config } : {}),
    ...(settings.browser_emulation ? { browser_emulation: settings.browser_emulation } : {}),
    ...(settings.java_vuser ? { java_vuser: settings.java_vuser } : {}),
    ...protocolSections,
  } as ScriptConfig
}
// runtime-settings-projection-end
