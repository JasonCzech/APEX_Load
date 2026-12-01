import InfoPopover from './ux/InfoPopover'
import './recordingSharedControls.css'

export type RecordingHelpFieldId =
  | 'http_script_level'
  | 'resource_mode'
  | 'scrub_sensitive'
  | 'disable_quic'
  | 'start_signed_in'
  | 'split_at_transactions'
  | 'verify_visible_browser'

interface RecordingPopoverCopy {
  label: string
  title: string
  summary: string
}

const POPOVER_COPY: Record<RecordingHelpFieldId, RecordingPopoverCopy> = {
  http_script_level: {
    label: 'About HTTP script level',
    title: 'HTTP script level',
    summary: 'URL-based replays each recorded HTTP request directly (default); HTML-based generates higher-level link and form actions.',
  },
  resource_mode: {
    label: 'About non-HTML resources',
    title: 'Non-HTML resources',
    summary: 'Controls whether CSS, images, and scripts are fetched at replay (default), embedded inside the page step, or emitted as separate steps.',
  },
  scrub_sensitive: {
    label: 'About scrub sensitive credentials and headers',
    title: 'Scrub sensitive credentials',
    summary: 'Replaces detected passwords, tokens, and Authorization or Cookie headers with {{secret.*}} placeholders during capture and conversion instead of keeping plaintext literals.',
  },
  disable_quic: {
    label: 'About disable HTTP/3 (QUIC)',
    title: 'Disable HTTP/3 (QUIC)',
    summary: 'Forces Chromium to use HTTP/1.1 or HTTP/2 so the controller capture and side-car HAR observe every request cleanly.',
  },
  start_signed_in: {
    label: 'About start signed in',
    title: 'Start signed in',
    summary: 'Reuses a saved Playwright cookie and storage snapshot from an earlier recording so setup steps begin authenticated.',
  },
  split_at_transactions: {
    label: 'About split into one script per transaction',
    title: 'Split into one script per transaction',
    summary: 'Emits a separate script for each transaction marker instead of one monolithic flow.',
  },
  verify_visible_browser: {
    label: 'About verify in a visible browser',
    title: 'Verify in a visible browser',
    summary: 'Runs replay verification in a visible browser window on your computer through the Recording Agent for sites that block headless browsers.',
  },
}

export default function RecordingHelpPopover({
  fieldId,
  onSelectHelpField,
}: {
  fieldId: RecordingHelpFieldId
  onSelectHelpField?: (fieldId: RecordingHelpFieldId) => void
}) {
  const copy = POPOVER_COPY[fieldId]
  return (
    <InfoPopover
      label={copy.label}
      title={copy.title}
      triggerClassName="rec-help-popover-btn"
      trigger={<span aria-hidden="true">?</span>}
      onOpenChange={(open) => {
        if (open) onSelectHelpField?.(fieldId)
      }}
    >
      <p>{copy.summary}</p>
    </InfoPopover>
  )
}
