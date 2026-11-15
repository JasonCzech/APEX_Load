import { normalizeRuntimeProtocol } from './canonicalRuntimeTaxonomy'

// SOAP requests are POST XML: the GET/HTML response cache, the browser cache
// simulation and the embedded-resource download filter never act on them.
// Author, Import and the scenario editor say so from this one list.

export type SoapInactiveBlock = 'http_cache' | 'browser_emulation_cache' | 'download_filters'

export interface SoapInactiveBlockNote {
  /** The badge's test id (Author's, kept for every surface). */
  testId: string
  text: string
  /** The catalog paths (config.*) the note covers. */
  paths: readonly string[]
}

export const SOAP_INACTIVE_BLOCKS: Readonly<Record<SoapInactiveBlock, SoapInactiveBlockNote>> = {
  http_cache: {
    testId: 'soap-inactive-cache-resource-badge',
    text: 'Inactive for POST XML SOAP requests (GET/HTML cache & resource policies do not apply)',
    paths: [
      'config.http.cache_enabled',
      'config.http.cache_max_unused_iterations',
      'config.http.cache_excluded_mime_types',
      'config.browser_emulation.cache.simulate_cache',
      'config.browser_emulation.cache.clear_cache_for_new_user',
    ],
  },
  browser_emulation_cache: {
    testId: 'soap-inactive-browser-emulation-cache-badge',
    text: 'Inactive for POST XML SOAP requests (GET/HTML cache & non-HTML resources only)',
    paths: [
      'config.browser_emulation.cache.cache_content_urls',
      'config.browser_emulation.cache.check_newer_versions',
      'config.browser_emulation.cache.download_non_html_resources',
      'config.browser_emulation.cache.simulate_prefetch',
    ],
  },
  download_filters: {
    testId: 'soap-inactive-web-resource-badge',
    text: 'Inactive for POST XML SOAP requests (GET/HTML resource filter only)',
    paths: ['config.web_runtime.download_filters.mode', 'config.web_runtime.download_filters.hosts'],
  },
}

/** soap.namespaces are declared on engine-generated envelopes only; raw XML bodies are sent as written. */
export const SOAP_NAMESPACES_BODY_MODE_NOTE = 'Applies when action.soap.body_mode is generated'

/** The SOAP inactivity note for a catalog path (config.* or an override path), if it has one. */
export function soapInactiveNote(path: string): string | undefined {
  const configPath = path.startsWith('config.') ? path : `config.${path}`
  return Object.values(SOAP_INACTIVE_BLOCKS).find(block => block.paths.includes(configPath))?.text
}

/** Whether every protocol a mount stands for is SOAP (the notes apply to no other protocol). */
export function protocolsAreAllSoap(protocols: ReadonlyArray<string | undefined>): boolean {
  return protocols.length > 0 && protocols.every(protocol => normalizeRuntimeProtocol(protocol) === 'soap')
}
