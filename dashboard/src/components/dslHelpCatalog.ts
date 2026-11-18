import { useEffect, useState } from 'react'
import { request } from '../hooks/apiClient'

export interface RuntimeConfigFieldRichHelp {
  readonly path: string
  readonly what_it_does: string
  readonly implications?: string
  readonly option_notes?: Readonly<Record<string, string>>
}

export interface DslKeywordHelp {
  readonly scope: string
  readonly key: string
  readonly label: string
  readonly type: string
  readonly summary: string
  readonly what_it_does: string
  readonly implications?: string
  readonly example?: string
  readonly option_notes?: Readonly<Record<string, string>>
}

export interface DslTemplateHelp {
  readonly key: string
  readonly syntax: string
  readonly category: string
  readonly summary: string
  readonly what_it_does: string
  readonly implications?: string
  readonly example?: string
}

export interface DslHelpCatalogDoc {
  readonly config_fields: readonly RuntimeConfigFieldRichHelp[]
  readonly keywords: readonly DslKeywordHelp[]
  readonly templates: readonly DslTemplateHelp[]
}

export const EMPTY_DSL_HELP_CATALOG: DslHelpCatalogDoc = {
  config_fields: [],
  keywords: [],
  templates: [],
}

let cachedHelpCatalog: DslHelpCatalogDoc | null = null
let pendingHelpLoad: Promise<DslHelpCatalogDoc> | null = null
const listeners = new Set<() => void>()

function notifyListeners() {
  for (const listener of listeners) {
    listener()
  }
}

export function getCachedDslHelpCatalog(): DslHelpCatalogDoc | null {
  return cachedHelpCatalog
}

export function setCachedDslHelpCatalogForTests(catalog: DslHelpCatalogDoc | null) {
  cachedHelpCatalog = catalog
  pendingHelpLoad = null
  notifyListeners()
}

export function resetCachedDslHelpCatalogForTests() {
  setCachedDslHelpCatalogForTests(null)
}

export async function loadDslHelpCatalog(): Promise<DslHelpCatalogDoc> {
  if (cachedHelpCatalog) return cachedHelpCatalog
  if (pendingHelpLoad) return pendingHelpLoad
  pendingHelpLoad = Promise.resolve(request<DslHelpCatalogDoc>('/dsl/help-catalog'))
    .then(doc => {
      if (doc && Array.isArray(doc.config_fields) && Array.isArray(doc.keywords) && Array.isArray(doc.templates)) {
        cachedHelpCatalog = doc
        notifyListeners()
        return doc
      }
      pendingHelpLoad = null
      return EMPTY_DSL_HELP_CATALOG
    })
    .catch(() => {
      pendingHelpLoad = null
      return EMPTY_DSL_HELP_CATALOG
    })
  return pendingHelpLoad
}

export function useDslHelpCatalog(enabled = true): { catalog: DslHelpCatalogDoc; loading: boolean } {
  const [catalog, setCatalog] = useState<DslHelpCatalogDoc>(() => cachedHelpCatalog ?? EMPTY_DSL_HELP_CATALOG)
  const [loading, setLoading] = useState(() => enabled && !cachedHelpCatalog)

  useEffect(() => {
    const sync = () => {
      if (cachedHelpCatalog) {
        setCatalog(cachedHelpCatalog)
        setLoading(false)
      } else {
        setCatalog(EMPTY_DSL_HELP_CATALOG)
      }
    }
    listeners.add(sync)
    let cancelled = false
    if (cachedHelpCatalog) {
      setCatalog(cachedHelpCatalog)
      setLoading(false)
    } else if (enabled) {
      setLoading(true)
      void loadDslHelpCatalog().then(loaded => {
        if (cancelled) return
        setCatalog(loaded)
        setLoading(false)
      })
    } else {
      setLoading(false)
    }
    return () => {
      cancelled = true
      listeners.delete(sync)
    }
  }, [enabled])

  return { catalog, loading }
}

interface CatalogIndexes {
  configByPath: Map<string, RuntimeConfigFieldRichHelp>
  keywordByScopeKey: Map<string, DslKeywordHelp>
  templateByKey: Map<string, DslTemplateHelp>
}

const catalogIndexCache = new WeakMap<DslHelpCatalogDoc, CatalogIndexes>()

const KEYWORD_SEARCH_ORDER = [
  'script',
  'action',
  'extractor',
  'extractor_scope',
  'assertion',
  'control',
  'parameter',
  'data_source',
  'config_section',
] as const

function getIndexes(catalog: DslHelpCatalogDoc): CatalogIndexes {
  const cached = catalogIndexCache.get(catalog)
  if (cached) return cached
  const configByPath = new Map<string, RuntimeConfigFieldRichHelp>()
  for (const entry of catalog.config_fields) {
    configByPath.set(entry.path, entry)
  }
  const keywordByScopeKey = new Map<string, DslKeywordHelp>()
  for (const kw of catalog.keywords) {
    keywordByScopeKey.set(`${kw.scope}.${kw.key}`, kw)
  }
  const templateByKey = new Map<string, DslTemplateHelp>()
  for (const tpl of catalog.templates) {
    templateByKey.set(tpl.key, tpl)
  }
  const indexes: CatalogIndexes = { configByPath, keywordByScopeKey, templateByKey }
  catalogIndexCache.set(catalog, indexes)
  return indexes
}

/** Looks up rich domain help for a config path (the `config.` prefix is optional). */
export function lookupConfigRichHelp(catalog: DslHelpCatalogDoc, path: string): RuntimeConfigFieldRichHelp | undefined {
  const trimmed = path.trim()
  if (!trimmed) return undefined
  const normalized = trimmed.startsWith('config.') ? trimmed : `config.${trimmed}`
  return getIndexes(catalog).configByPath.get(normalized)
}

/** Looks up structural DSL keyword help by scope and key (or dotted `<scope>.<key>`). */
export function lookupKeywordHelp(catalog: DslHelpCatalogDoc, scope: string, key: string): DslKeywordHelp | undefined {
  const normKey = key.trim().toLowerCase()
  if (!normKey) return undefined
  const normScope = scope.trim().toLowerCase()
  const { keywordByScopeKey } = getIndexes(catalog)
  if (normScope) {
    return keywordByScopeKey.get(`${normScope}.${normKey}`)
  }
  const dotIdx = normKey.indexOf('.')
  if (dotIdx > 0 && dotIdx < normKey.length - 1) {
    let scoped = normKey.slice(0, dotIdx)
    if (scoped === 'config') scoped = 'config_section'
    const bare = normKey.slice(dotIdx + 1)
    const hit = keywordByScopeKey.get(`${scoped}.${bare}`)
    if (hit) return hit
  }
  for (const candidate of KEYWORD_SEARCH_ORDER) {
    const hit = keywordByScopeKey.get(`${candidate}.${normKey}`)
    if (hit) return hit
  }
  return undefined
}

/** Resolves a `{{...}}` template token or expression to its canonical template help card. */
export function lookupTemplateHelp(catalog: DslHelpCatalogDoc, expr: string): DslTemplateHelp | undefined {
  let trimmed = expr.trim()
  if (!trimmed) return undefined
  if (trimmed.startsWith('{{')) {
    trimmed = trimmed.slice(2)
    if (trimmed.endsWith('}}')) trimmed = trimmed.slice(0, -2)
    trimmed = trimmed.trim()
  }
  if (!trimmed) return undefined
  const paren = trimmed.indexOf('(')
  if (paren >= 0) {
    trimmed = trimmed.slice(0, paren).trim()
  }
  let lower = trimmed.toLowerCase()
  if (lower === 'fn.uuid.v4') lower = 'fn.uuid'
  const { templateByKey } = getIndexes(catalog)
  const exact = templateByKey.get(lower)
  if (exact) return exact
  for (const ns of ['param', 'var', 'secret', 'env', 'data', 'file'] as const) {
    if (lower.startsWith(`${ns}.`)) {
      return templateByKey.get(ns)
    }
  }
  return undefined
}
