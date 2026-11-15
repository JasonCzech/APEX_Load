// One wording for config.log.redact_run_evidence on every surface (Author,
// scenario group editor, Import, debugger). The engine registers script-sourced
// credential values for redaction only when the setting is explicitly on;
// project secret-store values are hidden either way, and the interactive
// debugger shows script values whatever the setting says.

// Matches the backend config catalog label (pkg/dsl/config_catalog.go).
export const RUN_EVIDENCE_REDACTION_LABEL = 'Redact script credentials in run evidence'

export const RUN_EVIDENCE_REDACTION_NOTE = 'Off by default. When on, credentials written in the script, and sensitive headers, cookies and tokens the script sends, are also redacted from run logs, snapshots, reports and archives. Project secret-store values are always hidden. The interactive debugger shows script values either way. Does not change the script itself.'

export const RUN_EVIDENCE_REDACTION_EFFECT = 'When on, redacts credentials written in the script from run logs, snapshots, reports and archives; project secret-store values are always hidden.'

export const RUN_EVIDENCE_REDACTION_OFF_SUMMARY = 'Off (script values visible; project secret-store values always hidden)'

export const DEBUGGER_REDACTION_NOTE = 'Project secret-store values are always hidden. Credentials and other values written in the script are shown in debugger sessions and exports.'
