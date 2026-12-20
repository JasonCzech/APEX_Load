import type { ImportActiveReviewTab } from './importRightRailState'
import type { WorkspaceHelpTopic } from './ux/WorkspaceCompanionRail'

export const IMPORT_REVIEW_TAB_GUIDES: Record<ImportActiveReviewTab, WorkspaceHelpTopic> = {
  review: {
    id: 'import.tab.review',
    eyebrow: 'Import review · Issues & readiness',
    title: 'Review & resolve findings',
    summary: 'Triage blocking issues, warnings, and protocol gates before saving or launching one-iteration replay.',
    points: [
      'Blockers prevent accurate target replay until repaired or reconfigured; warnings and review notes document behavioral differences.',
      'Select any finding to inspect affected locations, preview guided repairs, or jump directly to the related settings tab.',
    ],
  },
  credentials: {
    id: 'import.tab.credentials',
    eyebrow: 'Import review · Secrets & auth',
    title: 'Credential bindings',
    summary: 'Decide how detected tokens, passwords, and API keys are stored in the saved script.',
    points: [
      'Replace hardcoded or redacted credentials with {{secret.NAME}} references backed by Project Secrets; existing secret values are never revealed or overwritten.',
      'Server-confirmed imported values may remain preserved when allowed, or be left as references to configure before replay.',
    ],
  },
  data: {
    id: 'import.tab.data',
    eyebrow: 'Import review · Parameters & datasets',
    title: 'Data & parameters',
    summary: 'Inspect imported parameter rules, CSV data sources, row allocation capacity, and optional literal substitutions.',
    points: [
      'Verify unique/sequential selection and exhaustion rules on Parameters, then check VUser row capacity under Allocation preview.',
      'Apply optional host or variable substitutions across generated scripts before saving.',
    ],
  },
  runtime: {
    id: 'import.tab.runtime',
    eyebrow: 'Import review · Execution config',
    title: 'Runtime settings',
    summary: 'Compare source runtime settings against the generated APEX Load config.* values.',
    points: [
      'Focus first on settings marked Requires decision or Preserved only to confirm pacing, think time, TLS, proxy, and error handling.',
      'Click any editable runtime field to view its exact config.* schema documentation in this panel.',
    ],
  },
  dsl: {
    id: 'import.tab.dsl',
    eyebrow: 'Import review · Generated JSON',
    title: 'DSL Preview',
    summary: 'Read-only view of the generated APEX Load JSON DSL script before saving to the library.',
    points: [
      'Filter by section (config, parameters, init, actions, teardown) or jump to an individual action.',
      'Download the complete review JSON when auditing large multi-hundred-step conversions.',
    ],
  },
  source: {
    id: 'import.tab.source',
    eyebrow: 'Import review · Traceability',
    title: 'Source Mapping',
    summary: 'Side-by-side traceability between original source files and generated APEX Load DSL actions.',
    points: [
      'Filter by Converted, Preserved, Needs review, or Unsupported mappings and click either pane to highlight its counterpart.',
    ],
  },
}

export const IMPORT_FIELD_HELP_TOPICS: Record<string, WorkspaceHelpTopic> = {
  'import.destination_folder': {
    id: 'import.destination_folder',
    eyebrow: 'Import · Save destination',
    title: 'Destination folder',
    summary: 'Choose which project script folder receives the converted drafts when saved (defaults to Project root).',
    points: [
      'Selecting or creating a folder keeps imported scripts organized by API, collection, or release.',
    ],
  },
  'import.source_file': {
    id: 'import.source_file',
    eyebrow: 'Import · Source',
    title: 'Primary source artifact',
    summary: 'Drop or browse the source specification, archive, or capture file to inspect.',
    points: [
      'Validation runs deterministically on upload without saving anything to the script library until you confirm.',
    ],
  },
  'import.script_name': {
    id: 'import.script_name',
    eyebrow: 'Import · Identity',
    title: 'Script name',
    summary: 'Overrides the default script name derived from the contract title, collection, or archive metadata.',
    points: [
      'Leave blank to let the importer infer the name from the uploaded document.',
    ],
  },
  'import.base_url': {
    id: 'import.base_url',
    eyebrow: 'Import · Target',
    title: 'Base URL override',
    summary: 'Overrides the server or environment base URL used for relative request targets in the generated script.',
    points: [
      'Leave blank to keep the host declared in the specification or first recorded URL.',
    ],
  },
  'import.postman_environment': {
    id: 'import.postman_environment',
    eyebrow: 'Postman · Source',
    title: 'Postman environment file',
    summary: 'Optional exported Postman environment JSON used to resolve {{variable}} references and surface secret bindings.',
  },
  'import.postman_think_time': {
    id: 'import.postman_think_time',
    eyebrow: 'Postman · Timing',
    title: 'Default think time (ms)',
    summary: 'Baseline think time applied between imported Postman requests unless request-level scripts override it.',
  },
  'import.postman_assertions': {
    id: 'import.postman_assertions',
    eyebrow: 'Postman · Checks',
    title: 'Add status assertions',
    summary: 'Adds default HTTP 2xx/3xx response status assertions to imported requests that do not already declare pm.test status checks.',
  },
  'import.postman_data_source': {
    id: 'import.postman_data_source',
    eyebrow: 'Postman · Parameters',
    title: 'Generate parameter data source',
    summary: 'Creates a script CSV dataset for detected environment or collection test-data values so VUsers can cycle across rows.',
  },
  'import.har_comparison': {
    id: 'import.har_comparison',
    eyebrow: 'HAR · Correlation diff',
    title: 'Comparison HAR',
    summary: 'Optional second HAR capture recorded by repeating the same journey with a different session or user.',
    points: [
      'Comparing baseline and second captures isolates dynamic tokens (CSRF, OAuth, viewstate) automatically for correlation.',
    ],
  },
  'import.har_merge_files': {
    id: 'import.har_merge_files',
    eyebrow: 'HAR · Merge captures',
    title: 'More captures to merge',
    summary: 'Extra HAR captures of the same journey, for example from several devices or sessions, converted together with the first file into one script.',
    points: [
      'Requests from every file are ordered by their recorded start time, so correlation works across the files.',
      'A request that an earlier file already holds (same method, URL, start time and body) is dropped once.',
      'Up to 20 files, 300 MiB in all. The comparison HAR stays a separate recording to compare against.',
    ],
  },
  'import.har_retention_days': {
    id: 'import.har_retention_days',
    eyebrow: 'HAR · Evidence',
    title: 'Retention days',
    summary: 'Sets how many days the protected source capture and evidence archive remain stored in the workspace.',
  },
  'import.har_include_static': {
    id: 'import.har_include_static',
    eyebrow: 'HAR · Filtering',
    title: 'Include static assets',
    summary: 'Keeps CSS, fonts, stylesheets, and image requests in the generated action timeline instead of letting runtime page-resource fetching handle them.',
  },
  'import.har_step_transactions': {
    id: 'import.har_step_transactions',
    eyebrow: 'HAR · Transactions',
    title: 'Time each user step as a transaction',
    summary: 'Splits the HAR capture at pauses longer than the think-time threshold and wraps each user step in timed transaction markers.',
  },
  'import.har_concurrency': {
    id: 'import.har_concurrency',
    eyebrow: 'HAR · Replay',
    title: 'Replay parallel browser requests concurrently',
    summary: 'Groups requests that overlapped in the browser waterfall into concurrent http_sequence blocks.',
  },
  'import.har_filter_telemetry': {
    id: 'import.har_filter_telemetry',
    eyebrow: 'HAR · Filtering',
    title: 'Filter client telemetry beacons',
    summary: 'Excludes analytics, logging, and Salesforce Aura InstrumentationBeacon POST requests that add noise or unexported-body blockers.',
  },
  'import.har_salvage': {
    id: 'import.har_salvage',
    eyebrow: 'HAR · Recovery',
    title: 'Recover truncated HAR entries',
    summary: 'Imports complete request/response records from a capture that ended abruptly before Chrome closed the log JSON cleanly.',
  },
  'import.http_version_mode': {
    id: 'import.http_version_mode',
    eyebrow: 'Import · Transport',
    title: 'HTTP version in generated script',
    summary: 'Controls whether captured HTTP/1.1 or HTTP/2 negotiations upgrade to automatic negotiation or pin the recorded protocol version.',
  },
  'import.soap_version': {
    id: 'import.soap_version',
    eyebrow: 'WSDL · Protocol',
    title: 'SOAP version',
    summary: 'Forces SOAP 1.1 (text/xml + SOAPAction) or SOAP 1.2 (application/soap+xml) when generating operation envelopes.',
  },
  'import.asyncapi_brokers': {
    id: 'import.asyncapi_brokers',
    eyebrow: 'AsyncAPI · Messaging',
    title: 'Broker override',
    summary: 'Comma-separated bootstrap broker hosts overriding the server URLs declared inside the AsyncAPI document.',
  },
  'import.asyncapi_channels': {
    id: 'import.asyncapi_channels',
    eyebrow: 'AsyncAPI · Filtering',
    title: 'Channel filter',
    summary: 'Comma-separated topic or channel glob patterns restricting which AsyncAPI channels become script actions.',
  },
  'import.asyncapi_serialization': {
    id: 'import.asyncapi_serialization',
    eyebrow: 'AsyncAPI · Schema',
    title: 'Serialization & schema registry',
    summary: 'Selects Avro or JSON Schema framing and optional schema registry URL/ID/subject metadata for generated Kafka or JMS payloads.',
  },
  'import.asyncapi_mock': {
    id: 'import.asyncapi_mock',
    eyebrow: 'AsyncAPI · Execution',
    title: 'Use mock broker',
    summary: 'Defaults generated messaging steps to the in-memory mock broker so you can validate scripts before connecting live cluster credentials.',
  },
  'import.agentforce': {
    id: 'import.agentforce',
    eyebrow: 'HAR / OpenAPI · Salesforce',
    title: 'Make Agentforce replay-ready',
    summary: 'Rewrites detected Agentforce Agent API exchanges to acquire an OAuth2 token in init, correlate session IDs, consume SSE streams, and end sessions in teardown.',
  },
  'import.jmeter_timestamp': {
    id: 'import.jmeter_timestamp',
    eyebrow: 'JMeter · Parameters',
    title: 'Timestamp policy',
    summary: 'Chooses how ambiguous JMeter __time / __timeShift expressions translate into APEX {{fn.timestamp.*}} functions or parameter formats.',
  },
  'import.esa_archive': {
    id: 'import.esa_archive',
    eyebrow: 'LoadRunner · Source',
    title: 'Script archives & folders',
    summary: 'Drop one or more VuGen .zip/.usz bundles or an entire unpacked VuGen folder (replay result directories and backup files are filtered out automatically).',
  },
  'import.esa_preservation': {
    id: 'import.esa_preservation',
    eyebrow: 'LoadRunner · Review fidelity',
    title: 'Preservation & blocking gates',
    summary: 'Controls whether transactions, assertions, or partially converted/non-executable VuGen APIs are marked as replay blockers requiring Guided Repair.',
  },
  'import.bruno_source': {
    id: 'import.bruno_source',
    eyebrow: 'Bruno · Source',
    title: 'Collection bundle',
    summary: 'Drop an OpenCollection YAML folder (opencollection.yml/yaml), classic bruno.json folder, or compressed collection archive.',
  },
  'import.sample_format': {
    id: 'import.sample_format',
    eyebrow: 'Sample · Source',
    title: 'Sample format & payload',
    summary: 'Switch between Raw HTTP, cURL commands, REST JSON, HAR snippets, or Java-over-HTTP base64 payloads.',
  },
  'import.oracle_package': {
    id: 'import.oracle_package',
    eyebrow: 'Oracle / Siebel · Review',
    title: 'Enterprise package classification',
    summary: 'Selects Oracle E-Business Suite, Oracle NCA, or Siebel context (or auto-detect) to calibrate correlation and bridge diagnostics.',
  },
  'import.oracle_source': {
    id: 'import.oracle_source',
    eyebrow: 'Oracle / Siebel · Source',
    title: 'Source excerpts & supporting files',
    summary: 'Paste snippets or attach logs/HAR captures so APEX can assess compatibility without executing or saving a runnable script.',
  },
  'import.yaml_choice': {
    id: 'import.yaml_choice',
    eyebrow: 'YAML · Importer routing',
    title: 'Choose Bruno or OpenAPI importer',
    summary: 'Select Bruno Collection for OpenCollection YAML folders or OpenAPI / Swagger for REST API specifications.',
  },
  'import.repair_filter': {
    id: 'import.repair_filter',
    eyebrow: 'Import review · Guided Repair',
    title: 'Issue search & severity filters',
    summary: 'Filter unresolved blockers, warnings, review notes, or already resolved items across the imported script.',
  },
  'import.repair_allocation': {
    id: 'import.repair_allocation',
    eyebrow: 'Import review · Allocation check',
    title: 'Preview row allocation',
    summary: 'Simulates unique/block parameter slicing across Planned VUsers and iterations to detect row exhaustion before saving.',
  },
  'import.issue_workspace': {
    id: 'import.issue_workspace',
    eyebrow: 'Import review · Findings',
    title: 'Issue queue & filters',
    summary: 'Search source locations and filter grouped findings by severity or session review status.',
  },
  'import.credentials_review': {
    id: 'import.credentials_review',
    eyebrow: 'Import review · Secrets',
    title: 'Credential group filters',
    summary: 'Filter credential groups by setup state or search affected request paths before applying {{secret.*}} bindings.',
  },
  'import.runtime_filters': {
    id: 'import.runtime_filters',
    eyebrow: 'Import review · Runtime',
    title: 'Runtime mapping filters',
    summary: 'Filter imported settings by canonical section, mapping status (Requires decision, Mapped, Preserved only), or provenance.',
  },
  'import.parameter_inventory': {
    id: 'import.parameter_inventory',
    eyebrow: 'Import review · Data',
    title: 'Parameter & dataset filters',
    summary: 'Filter imported parameters by type, backing data source, or definition attention flags.',
  },
  'import.source_mapping': {
    id: 'import.source_mapping',
    eyebrow: 'Import review · Source mapping',
    title: 'Captured source & mapping filters',
    summary: 'Switch between captured source files and filter mappings by function, target action, or conversion status.',
  },
}

export function resolveImportFieldHelpTopic(key: string | null | undefined): WorkspaceHelpTopic | null {
  if (!key) return null
  return IMPORT_FIELD_HELP_TOPICS[key] ?? null
}
