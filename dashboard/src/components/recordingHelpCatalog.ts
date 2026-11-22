import type { RecordingHelpFieldId } from './RecordingHelpPopover'
import type { ScriptsRecordMethod } from '../appRouting'

export type RecordingStage = 'setup' | 'capture' | 'review'

export interface RecordingHelpLink {
  label: string
  href: string
}

export const RECORDING_AND_CORRELATION_DOCS: RecordingHelpLink = {
  label: 'Recording & correlation',
  href: '#/docs?guide=user-guide&article=replay&section=recording-and-correlation',
}

export const RECORDING_PROFILES_DOCS: RecordingHelpLink = {
  label: 'Recording profiles',
  href: '#/docs?guide=user-guide&article=recording-profiles',
}

export const RECORDING_AGENT_DOCS: RecordingHelpLink = {
  label: 'Recording Agent',
  href: '#/docs?guide=user-guide&article=recording-agent',
}

export const RECORDING_HELP_DOCS_LINKS: readonly RecordingHelpLink[] = [
  RECORDING_AND_CORRELATION_DOCS,
  RECORDING_PROFILES_DOCS,
  RECORDING_AGENT_DOCS,
]

export interface RecordingFieldHelpDetail {
  id: RecordingHelpFieldId
  title: string
  scope: string
  summary: string
  guidance: string
  defaultValue: string
  tradeOff: string
  docsLinks: readonly RecordingHelpLink[]
}

export const RECORDING_FIELD_HELP: Record<RecordingHelpFieldId, RecordingFieldHelpDetail> = {
  http_script_level: {
    id: 'http_script_level',
    title: 'HTTP script level',
    scope: 'HTTP conversion',
    summary: 'Controls whether the generated HTTP companion script replays individual HTTP requests directly (URL-based) or groups page navigations and form submissions as HTML-based actions.',
    guidance: 'Use URL-based for API-heavy single-page apps, JSON backends, and deterministic correlation. Use HTML-based when you want higher-level link and form submission steps for traditional multi-page web apps.',
    defaultValue: 'URL-based (recorder default)',
    tradeOff: 'HTML-based relies on page links and form markup in HTML responses, whereas URL-based replays the exact request timeline captured in the HAR.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS, RECORDING_PROFILES_DOCS],
  },
  resource_mode: {
    id: 'resource_mode',
    title: 'Non-HTML resources',
    scope: 'Recording profile',
    summary: 'Determines how CSS, scripts, fonts, and images discovered during a page load appear in the converted HTTP script.',
    guidance: 'Keep Downloaded at replay for clean scripts that fetch embedded page resources only when Download non-HTML resources is enabled. Choose In the page step (EXTRARES) to pin exact captured resources with browser-cache simulation, or Separate steps to inspect or time each resource individually.',
    defaultValue: 'Downloaded at replay (runtime)',
    tradeOff: 'Separate steps make asset requests explicit in the script timeline but increase action count; runtime mode keeps scripts compact and adapts when pages change.',
    docsLinks: [RECORDING_PROFILES_DOCS, RECORDING_AND_CORRELATION_DOCS],
  },
  scrub_sensitive: {
    id: 'scrub_sensitive',
    title: 'Scrub sensitive credentials and headers',
    scope: 'Capture & conversion',
    summary: 'Replaces detected passwords, OTP inputs, Authorization headers, Cookie headers, and sensitive WebSocket payloads with {{secret.*}} placeholders during capture and conversion.',
    guidance: 'Enable this when recordings or exported HAR artifacts are shared across teams and must not retain plaintext credentials. Leave it off when you want Credential review to inspect recorded values and choose between keeping literals or binding to Project secrets.',
    defaultValue: 'Off (keep literals until reviewed; replay outputs always redact secrets)',
    tradeOff: 'Scrubbed recordings require configuring matching Project secrets before load execution and cannot reveal the original recorded token if you later need to correlate it.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS, RECORDING_PROFILES_DOCS],
  },
  disable_quic: {
    id: 'disable_quic',
    title: 'Disable HTTP/3 (QUIC)',
    scope: 'Browser startup',
    summary: 'Launches the recorded Chromium session with QUIC disabled so browser requests stay on HTTP/1.1 or HTTP/2.',
    guidance: 'Turn this on when targets advertise HTTP/3 over UDP and requests bypass local proxy capture or appear incomplete in the side-car HAR.',
    defaultValue: 'Off (browser negotiates protocol normally)',
    tradeOff: 'Forces TCP-backed HTTP/1.1 or HTTP/2 during recording without changing your load scenario HTTP version settings later.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  start_signed_in: {
    id: 'start_signed_in',
    title: 'Start signed in',
    scope: 'Browser startup',
    summary: 'Seeds the new recording browser context with a Playwright cookie and localStorage snapshot saved from an earlier recording.',
    guidance: 'Stop a recording after signing in, click Save login state in Recent recordings, then choose that snapshot here to start subsequent journeys already authenticated.',
    defaultValue: 'No (start signed out)',
    tradeOff: 'Saved login states expire after 24 hours and do not include sessionStorage or IndexedDB; for multi-user load runs, prefer recording sign-in into Init with per-user data.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS, RECORDING_AGENT_DOCS],
  },
  split_at_transactions: {
    id: 'split_at_transactions',
    title: 'Split into one script per transaction',
    scope: 'Browser conversion',
    summary: 'Produces a separate saved script draft for each transaction marker recorded in the session instead of combining all steps into one script.',
    guidance: 'Use this when you recorded multiple independent user journeys in one browser session and want separate modular scripts in the library.',
    defaultValue: 'Off (one combined script)',
    tradeOff: 'Splitting keeps any sign-in steps where they were recorded rather than hoisting them into a shared Init section across outputs.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  verify_visible_browser: {
    id: 'verify_visible_browser',
    title: 'Verify in a visible browser',
    scope: 'Replay verification',
    summary: 'Runs single-user verification in a visible Chromium window on your workstation through the paired Recording Agent instead of a headless browser.',
    guidance: 'Enable this when a site returns HTTP 401, 403, or 429 to automated headless browsers during verification.',
    defaultValue: 'Off (headless verification)',
    tradeOff: 'Requires the Recording Agent to be connected and opens a desktop browser window while verification runs.',
    docsLinks: [RECORDING_AGENT_DOCS, RECORDING_AND_CORRELATION_DOCS],
  },
}

export interface RecordingStageHelp {
  title: string
  scope: string
  summary: string
  guidance: string
  docsLinks: readonly RecordingHelpLink[]
}

const STAGE_HELP: Record<ScriptsRecordMethod, Record<RecordingStage, RecordingStageHelp>> = {
  browser: {
    setup: {
      title: 'Set up browser recording',
      scope: 'Browser actions · Setup',
      summary: 'Configure the start URL, session name, initial script section, and optional Recording profile before launching Chromium.',
      guidance: 'Open Advanced options to add host filters, disable HTTP/3 (QUIC), enable sensitive scrubbing, or start signed in with a saved login state. If this controller cannot launch a browser locally, pair the Recording Agent below.',
      docsLinks: [RECORDING_AND_CORRELATION_DOCS, RECORDING_PROFILES_DOCS, RECORDING_AGENT_DOCS],
    },
    capture: {
      title: 'Live browser capture',
      scope: 'Browser actions · Capture',
      summary: 'Click, type, and navigate in the open Chromium window while steps appear chronologically in Captured steps.',
      guidance: 'Switch between Init, Main, and Teardown sections, mark transactions with Start and End, pick verification assertions, or select any captured step to inspect its details and selector candidates here.',
      docsLinks: [RECORDING_AND_CORRELATION_DOCS, RECORDING_AGENT_DOCS],
    },
    review: {
      title: 'Review recorded browser script',
      scope: 'Browser actions · Review',
      summary: 'Inspect generated outputs, captured steps, credential bindings, data parameters, and diagnostics before saving.',
      guidance: 'Set the Script name and conversion options, run Preview conversion to inspect outputs and HTTP correlations, verify the script, then save to the script library or open in Visual Editor.',
      docsLinks: [RECORDING_AND_CORRELATION_DOCS, RECORDING_PROFILES_DOCS],
    },
  },
  proxy: {
    setup: {
      title: 'Set up HTTP proxy recording',
      scope: 'HTTP proxy (advanced) · Setup',
      summary: 'Point your browser or HTTP client through the controller proxy, trust its CA certificate, and set host filters or a Recording profile.',
      guidance: 'Use Include hosts and Exclude hosts to keep out third-party analytics and noise. Toggle Record Cookie headers only if you need raw Cookie headers preserved instead of using the runtime cookie jar.',
      docsLinks: [RECORDING_AND_CORRELATION_DOCS, RECORDING_PROFILES_DOCS],
    },
    capture: {
      title: 'Live proxy capture',
      scope: 'HTTP proxy (advanced) · Capture',
      summary: 'Send traffic through the controller recording proxy and mark transaction boundaries as you move through the flow.',
      guidance: 'Watch the live request count and check for private-target rejections. Stop recording and disable your OS or browser proxy setting when finished.',
      docsLinks: [RECORDING_AND_CORRELATION_DOCS],
    },
    review: {
      title: 'Review proxy recording',
      scope: 'HTTP proxy (advanced) · Review',
      summary: 'Inspect or exclude captured requests, convert the session to an HTTP script, and resolve correlations and credentials.',
      guidance: 'Select any row in Captured requests to inspect its read-only details in the Details tab or edit its step name, transaction, and think time below the table before clicking Convert to script.',
      docsLinks: [RECORDING_AND_CORRELATION_DOCS, RECORDING_PROFILES_DOCS],
    },
  },
  device: {
    setup: {
      title: 'Set up phone or tablet capture',
      scope: 'Phone or tablet · Setup',
      summary: 'Pair the Recording Agent on a workstation on the same Wi-Fi network as your phone or tablet.',
      guidance: 'Choose the workstation network address, optionally enter allowed hosts or select a Recording profile, and click Start device capture to generate the QR setup page and proxy credentials.',
      docsLinks: [RECORDING_AGENT_DOCS, RECORDING_AND_CORRELATION_DOCS, RECORDING_PROFILES_DOCS],
    },
    capture: {
      title: 'Live device capture',
      scope: 'Phone or tablet · Capture',
      summary: 'Install and trust the Recording Proxy CA on the device, configure manual Wi-Fi proxy settings, and mark transactions as you use the app.',
      guidance: 'When finished, click Stop capture and turn off the Wi-Fi proxy on the phone or tablet so normal traffic resumes.',
      docsLinks: [RECORDING_AGENT_DOCS, RECORDING_AND_CORRELATION_DOCS],
    },
    review: {
      title: 'Review device capture',
      scope: 'Phone or tablet · Review',
      summary: 'Convert the captured mobile traffic to an HTTP script and review correlations, credentials, parameters, and diagnostics.',
      guidance: 'Choose HTTP version handling and parameterization options, click Convert to script, review each tab, and save the script to the library.',
      docsLinks: [RECORDING_AGENT_DOCS, RECORDING_PROFILES_DOCS],
    },
  },
}

export function getRecordingStageHelp(
  stage: RecordingStage,
  recordingMode: ScriptsRecordMethod,
): RecordingStageHelp {
  return STAGE_HELP[recordingMode]?.[stage] ?? STAGE_HELP.browser.setup
}
