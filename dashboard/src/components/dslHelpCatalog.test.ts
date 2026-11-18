import { describe, expect, it, vi, beforeEach } from 'vitest'
import {
  EMPTY_DSL_HELP_CATALOG,
  getCachedDslHelpCatalog,
  loadDslHelpCatalog,
  lookupConfigRichHelp,
  lookupKeywordHelp,
  lookupTemplateHelp,
  resetCachedDslHelpCatalogForTests,
} from './dslHelpCatalog'
import { GENERATED_DSL_HELP_CATALOG } from '../test/generated/dslHelpCatalogFixture'

const mockRequest = vi.fn()
vi.mock('../hooks/apiClient', () => ({
  request: (...args: unknown[]) => mockRequest(...args),
}))

describe('dslHelpCatalog', () => {
  beforeEach(() => {
    resetCachedDslHelpCatalogForTests()
    mockRequest.mockReset()
  })

  it('fetches /dsl/help-catalog once and caches results', async () => {
    mockRequest.mockResolvedValue(GENERATED_DSL_HELP_CATALOG)
    const first = await loadDslHelpCatalog()
    const second = await loadDslHelpCatalog()
    expect(mockRequest).toHaveBeenCalledTimes(1)
    expect(mockRequest).toHaveBeenCalledWith('/dsl/help-catalog')
    expect(first).toBe(second)
    expect(getCachedDslHelpCatalog()).toBe(GENERATED_DSL_HELP_CATALOG)
  })

  it('falls back to EMPTY_DSL_HELP_CATALOG cleanly when fetch fails', async () => {
    mockRequest.mockRejectedValue(new Error('network down'))
    const doc = await loadDslHelpCatalog()
    expect(doc).toBe(EMPTY_DSL_HELP_CATALOG)
    expect(getCachedDslHelpCatalog()).toBeNull()
  })

  it('resolves config rich help with or without config. prefix', () => {
    expect(lookupConfigRichHelp(GENERATED_DSL_HELP_CATALOG, 'config.http.tls.min_version')?.what_it_does).toBeTruthy()
    expect(lookupConfigRichHelp(GENERATED_DSL_HELP_CATALOG, 'http.ip_version')?.option_notes?.ipv4).toBeTruthy()
    expect(lookupConfigRichHelp(GENERATED_DSL_HELP_CATALOG, '')).toBeUndefined()
  })

  it('resolves structural keywords by explicit scope, dotted path, and default search order', () => {
    expect(lookupKeywordHelp(GENERATED_DSL_HELP_CATALOG, 'script', 'protocol')?.option_notes?.http).toBeTruthy()
    expect(lookupKeywordHelp(GENERATED_DSL_HELP_CATALOG, '', 'extractor.on_miss')?.option_notes?.fail).toBeTruthy()
    expect(lookupKeywordHelp(GENERATED_DSL_HELP_CATALOG, '', 'config.kafka')?.scope).toBe('config_section')
    expect(lookupKeywordHelp(GENERATED_DSL_HELP_CATALOG, '', 'protocol')?.scope).toBe('script')
    expect(lookupKeywordHelp(GENERATED_DSL_HELP_CATALOG, 'parameter', 'selection')?.option_notes?.unique).toBeTruthy()
    expect(lookupKeywordHelp(GENERATED_DSL_HELP_CATALOG, 'data_source', 'strategy')?.option_notes?.pop).toBeTruthy()
  })

  it('resolves template functions and namespaces cleanly', () => {
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{fn.random(1,100)}}')?.key).toBe('fn.random')
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{fn.uuid.v4}}')?.key).toBe('fn.uuid')
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{fn.timestamp.rfc3339()}}')?.key).toBe('fn.timestamp.rfc3339')
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{param.user_id}}')?.key).toBe('param')
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{var.csrf}}')?.key).toBe('var')
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{secret.api_key}}')?.key).toBe('secret')
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{env.BASE_URL}}')?.key).toBe('env')
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{data.users.email}}')?.key).toBe('data')
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{file.cert}}')?.key).toBe('file')
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{run.id}}')?.key).toBe('run.id')
    expect(lookupTemplateHelp(GENERATED_DSL_HELP_CATALOG, '{{unknown.xyz}}')).toBeUndefined()
  })
})
