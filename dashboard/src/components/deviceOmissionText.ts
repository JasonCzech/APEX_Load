// The reasons a device file is left out of a run archive, in plain words; the
// report's own words (pkg/api deviceEvidenceReasonWords).
const WORDS: Record<string, string> = {
  artifact_limit: 'the run reached its limit on device files',
  artifact_too_large: 'too large',
  run_byte_limit: "there was no room left for device files (the run's size limit, or the load generator's scratch space)",
  archive_quota: 'the run archive had no room left',
  transfer_failed: 'could not be fetched from the load generator',
  invalid_artifact: 'failed its checks',
  duplicate: 'already in the archive',
  source_unavailable: 'the load generator could not be reached',
  safe_export: 'safe exports leave it out',
  receipt_refused: 'the run archive refused it',
  session_byte_limit: 'the session reached its video limit',
  screenshot_limit: 'the session reached its screenshot limit',
  secret_withheld: 'a secret reached the device',
  recording_failed: 'the recording failed',
  session_lost: 'the device session was lost',
  lost_clean_up_needed: 'the recording was lost and may still be on the iPad',
  not_ready: 'the device cloud did not have it ready in time',
  no_archive: 'the run had no archive',
  run_stopped: 'the run stopped first',
  index_limit: 'the list of video steps was full, so later steps are not placed',
  handoff_failed: 'could not be handed to the run archive',
  sessions_unavailable: 'the load generator\'s session list could not be fetched',
  retention_expired: 'past its retention',
  session_limit: 'the run had too many device sessions to list',
  log_unreadable: 'the device log was not kept',
}

export function deviceOmissionReasonText(reason: string): string {
  const key = reason.trim()
  return WORDS[key] ?? key.replace(/_/g, ' ')
}

/** Why files were left out, the most frequent reason first: "the recording failed (2); too large (1)". */
export function deviceOmissionSummary(counts: Record<string, number>): string {
  return Object.entries(counts)
    .filter(([, count]) => Number.isFinite(count) && count > 0)
    .sort(([a, left], [b, right]) => right - left || a.localeCompare(b))
    .map(([reason, count]) => `${deviceOmissionReasonText(reason)} (${count.toLocaleString('en-US')})`)
    .join('; ')
}
