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

export const RECORDING_EXTRA_FIELD_HELP: Record<string, Omit<RecordingFieldHelpDetail, 'id'> & { id: string }> = {
  recording_profile: {
    id: 'recording_profile',
    title: 'Recording profile',
    scope: 'Recorder setup',
    summary: 'Applies saved VuGen-style capture defaults (protocol rules, HTML/URL script mode, host allow/exclude filters, and correlation rules).',
    guidance: 'Keep None (recorder defaults) for ad-hoc recordings, or choose a project profile for repeatable enterprise app defaults.',
    defaultValue: 'None (recorder defaults)',
    tradeOff: 'You can inspect or customize saved project rules in Manage profiles without editing individual scripts.',
    docsLinks: [RECORDING_PROFILES_DOCS],
  },
  start_url: {
    id: 'start_url',
    title: 'Start URL',
    scope: 'Browser setup',
    summary: 'Initial web page opened in the recorded Chromium session as soon as recording begins.',
    guidance: 'Choose https:// or http:// and enter the login or entry URL of your application under test.',
    defaultValue: 'https:// (required before starting)',
    tradeOff: 'Navigations from this URL are recorded cleanly; redirecting before load finishes can emit extra redirect steps.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  session_name: {
    id: 'session_name',
    title: 'Session name',
    scope: 'Recording setup',
    summary: 'Display name used for this recording session in Recent recordings and as the default draft script name.',
    guidance: 'Name sessions after the business journey (for example Checkout Flow or Admin Login) so converted scripts are easy to find later.',
    defaultValue: 'Derived from URL host if omitted',
    tradeOff: 'You can still rename the generated script during Review before saving to the library.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  device_preset: {
    id: 'device_preset',
    title: 'Emulated device preset',
    scope: 'Browser setup',
    summary: 'Configures Chromium viewport dimensions, device pixel ratio, touch mode, and mobile User-Agent string.',
    guidance: 'Keep Desktop (default) for desktop web flows, or pick a phone/tablet preset to test responsive layouts.',
    defaultValue: 'Desktop (default)',
    tradeOff: 'Presets emulate mobile viewport and touch in Chromium on your workstation; to test real native/mobile apps, switch to Phone or tablet.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  initial_section: {
    id: 'initial_section',
    title: 'Initial section',
    scope: 'Browser setup',
    summary: 'Determines which script lifecycle block (Init, Main, or Teardown) receives the first captured steps.',
    guidance: 'Select Init when recording authentication steps that should run once per VUser, or Main for repeated user actions.',
    defaultValue: 'Main (actions)',
    tradeOff: 'You can switch sections mid-recording from the recorder bar or reorganize actions later in Author.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  capture_har: {
    id: 'capture_har',
    title: 'Capture side-car HAR',
    scope: 'Browser setup',
    summary: 'Captures underlying HTTP/HTTPS request and response traffic alongside browser UI actions.',
    guidance: 'Keep this enabled whenever you might convert the journey into a scalable protocol-level HTTP script during Review.',
    defaultValue: 'On',
    tradeOff: 'Disabling reduces capture payload size when only browser Playwright replay is needed.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  capture_hovers: {
    id: 'capture_hovers',
    title: 'Record hover actions',
    scope: 'Browser setup',
    summary: 'Captures pointer hover events over elements as explicit browser_hover steps.',
    guidance: 'Leave off unless navigation menus or tooltips open only when hovering before a click.',
    defaultValue: 'Off',
    tradeOff: 'Enabling on dense UIs can record accidental mouse-over steps that slow replay.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  allow_sidebar: {
    id: 'allow_sidebar',
    title: 'In-page advanced sidebar',
    scope: 'Browser startup',
    summary: 'Enables section switching, transaction markers, notes, and recent steps behind the recorder toolbar menu inside Chromium.',
    guidance: 'Uncheck only if the target site collides visually with overlays or you want a minimal pause/assert bar.',
    defaultValue: 'On',
    tradeOff: 'The minimal bar takes fewer pixels on compact viewports while moving step inspection to Recording Studio.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  screenshots: {
    id: 'screenshots',
    title: 'Capture per-step screenshots',
    scope: 'Browser startup',
    summary: 'Attaches visual thumbnails to captured browser steps so Review and selector debugging show exactly what rendered.',
    guidance: 'Keep enabled for visual diagnostics; turn off on very long flows where thumbnail capture adds overhead.',
    defaultValue: 'On',
    tradeOff: 'Thumbnails do not affect the exported HTTP or Browser DSL script.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  ws_payloads: {
    id: 'ws_payloads',
    title: 'Capture WebSocket frame payloads',
    scope: 'Browser startup',
    summary: 'Records WebSocket message frames exchanged during the browser session alongside HTTP traffic.',
    guidance: 'Keep enabled for apps using WebSockets, streaming, or real-time updates.',
    defaultValue: 'On',
    tradeOff: 'When Scrub sensitive is active, detected credentials in payloads are redacted before saving.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  include_hosts: {
    id: 'include_hosts',
    title: 'Include hosts filter',
    scope: 'Host filtering',
    summary: 'Restricts recording and conversion to requests targeting these comma-separated hosts (plus their subdomains).',
    guidance: 'Add your application and auth API domains here to automatically ignore external analytics, CDNs, and ads.',
    defaultValue: 'All hosts (merged with active Recording profile)',
    tradeOff: 'Omitting an SSO or API domain excludes it from the script; leave empty first if unsure which domains are called.',
    docsLinks: [RECORDING_PROFILES_DOCS, RECORDING_AND_CORRELATION_DOCS],
  },
  exclude_hosts: {
    id: 'exclude_hosts',
    title: 'Exclude hosts filter',
    scope: 'Host filtering',
    summary: 'Drops requests targeting these comma-separated domains (and their subdomains) during capture and conversion.',
    guidance: 'Use this to filter noisy third-party telemetry hosts (for example analytics.google.com) without maintaining a strict allow-list.',
    defaultValue: 'Profile defaults only',
    tradeOff: 'Excluded requests never enter the script or HAR review table.',
    docsLinks: [RECORDING_PROFILES_DOCS, RECORDING_AND_CORRELATION_DOCS],
  },
  also_create_http: {
    id: 'also_create_http',
    title: 'Create HTTP companion script',
    scope: 'Browser conversion',
    summary: 'Converts the captured side-car HAR into a protocol-level HTTP script alongside the Browser script.',
    guidance: 'Turn this on when you want a high-concurrency HTTP load script correlated directly from your browser walkthrough.',
    defaultValue: 'Off',
    tradeOff: 'Requires Capture side-car HAR to have been enabled during recording.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS, RECORDING_PROFILES_DOCS],
  },
  http_version_mode: {
    id: 'http_version_mode',
    title: 'HTTP version in generated script',
    scope: 'HTTP conversion',
    summary: 'Controls whether captured HTTP/1.1 or HTTP/2 requests upgrade to automatic negotiation or keep the exact captured version.',
    guidance: 'Keep Automatic/upgrade unless the target server requires pinned HTTP/1.1 or HTTP/2.',
    defaultValue: 'Upgrade / auto-negotiate',
    tradeOff: 'Pinning HTTP/1.1 prevents HTTP/2 multiplexing during load runs.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  parameterize_inputs: {
    id: 'parameterize_inputs',
    title: 'Parameterize inputs',
    scope: 'Conversion options',
    summary: 'Suggests and externalizes repeated user-entered values (usernames, searches, IDs) into script datasets or parameters.',
    guidance: 'Keep enabled so multi-VUser tests can replay distinct test data per virtual user instead of replaying hardcoded literals.',
    defaultValue: 'On',
    tradeOff: 'Review extracted parameters and credentials under the Parameters / Credentials tabs before saving.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS],
  },
  capture_cookies: {
    id: 'capture_cookies',
    title: 'Capture Cookie headers',
    scope: 'Proxy capture',
    summary: 'Preserves raw Cookie headers recorded on requests instead of delegating session cookies purely to the runtime cookie jar.',
    guidance: 'Leave off for standard cookie-based sessions so each VUser uses its own isolated runtime cookie jar; enable only for bespoke stateless cookie headers.',
    defaultValue: 'Off (runtime cookie jar)',
    tradeOff: 'Hardcoded Cookie headers often expire between runs unless re-correlated.',
    docsLinks: [RECORDING_AND_CORRELATION_DOCS, RECORDING_PROFILES_DOCS],
  },
  device_network_address: {
    id: 'device_network_address',
    title: 'Network address',
    scope: 'Phone or tablet setup',
    summary: 'Selects which workstation network interface listens for Wi-Fi proxy connections from your phone or tablet.',
    guidance: 'Pick the LAN Wi-Fi IP reachable by your mobile device on the same subnet.',
    defaultValue: 'First detected interface',
    tradeOff: 'VPN or virtual interfaces may be unreachable from physical mobile hardware.',
    docsLinks: [RECORDING_AGENT_DOCS, RECORDING_AND_CORRELATION_DOCS],
  },
}

export function resolveRecordingFieldHelp(
  id: string | null | undefined,
): (Omit<RecordingFieldHelpDetail, 'id'> & { id: string }) | undefined {
  if (!id) return undefined
  if (Object.prototype.hasOwnProperty.call(RECORDING_FIELD_HELP, id)) {
    return RECORDING_FIELD_HELP[id as RecordingHelpFieldId]
  }
  return RECORDING_EXTRA_FIELD_HELP[id]
}

