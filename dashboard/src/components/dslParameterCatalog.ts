import { useEffect, useState } from 'react'
import { request } from '../hooks/apiClient'
import { FALLBACK_DSL_PARAMETER_CATALOG } from './dslParameterCatalogFallback'

export type DslParameterFieldKind =
  | 'enum'
  | 'int'
  | 'string'
  | 'bool'
  | 'string_list'
  | 'optional_int64'
  | 'reference'
  | 'string_map'
  | 'int_map'
  | 'object'

export type DslParameterFieldGroup =
  | 'identity'
  | 'selection'
  | 'allocation'
  | 'generation'
  | 'format'
  | 'source_owned'

export interface DslParameterTypeMeta {
  type: string
  label: string
  summary: string
  aliases?: string[]
  data_backed: boolean
}

export interface DslParameterFieldMeta {
  name: string
  label: string
  description: string
  kind: DslParameterFieldKind
  options?: string[]
  type_options?: Record<string, string[]>
  group: DslParameterFieldGroup
  types: string[]
  advanced: boolean
  overridable: boolean
}

export interface DslDataSourceFieldMeta {
  name: string
  label: string
  description: string
  kind: DslParameterFieldKind
  options?: string[]
  types: string[]
  group: string
}

export interface DslParameterCatalog {
  types: DslParameterTypeMeta[]
  fields: DslParameterFieldMeta[]
  data_source_fields: DslDataSourceFieldMeta[]
}

export type DslParameterCatalogStatus = 'loading' | 'ready' | 'failed'

// Mirrors parameterFieldInertDefaults in pkg/dsl/parameter_catalog.go.
export const PARAMETER_INERT_DEFAULTS: Record<string, string> = {
  selection: 'sequential',
  on_exhaustion: 'wrap',
  pad_char: '0',
}

let cachedCatalog: DslParameterCatalog | null = null
let pendingLoad: Promise<DslParameterCatalog | null> | null = null

export function getCachedDslParameterCatalog(): DslParameterCatalog | null {
  return cachedCatalog
}

/** Test hook / manual injection. Pass null to reset. */
export function setCachedDslParameterCatalog(catalog: DslParameterCatalog | null): void {
  cachedCatalog = catalog
  pendingLoad = null
}

function isValidParameterCatalog(value: unknown): value is DslParameterCatalog {
  if (!value || typeof value !== 'object') return false
  const candidate = value as Partial<DslParameterCatalog>
  return Array.isArray(candidate.types)
    && Array.isArray(candidate.fields)
    && Array.isArray(candidate.data_source_fields)
}

/**
 * Load the parameter catalog once per session; failures or malformed payloads
 * resolve to null and allow a later retry.
 */
export function ensureDslParameterCatalog(): Promise<DslParameterCatalog | null> {
  if (cachedCatalog) return Promise.resolve(cachedCatalog)
  if (pendingLoad) return pendingLoad
  pendingLoad = Promise.resolve(request<DslParameterCatalog>('/dsl/parameter-catalog'))
    .then(catalog => {
      if (!isValidParameterCatalog(catalog)) {
        pendingLoad = null
        return null
      }
      cachedCatalog = catalog
      return catalog
    })
    .catch(() => {
      pendingLoad = null
      return null
    })
  return pendingLoad
}

/**
 * Never returns a null catalog: uses the built-in copy until the request
 * resolves, and falls back to it if loading fails.
 */
export function useDslParameterCatalog(): {
  catalog: DslParameterCatalog
  status: DslParameterCatalogStatus
  retry: () => void
} {
  const [state, setState] = useState<{
    catalog: DslParameterCatalog
    status: DslParameterCatalogStatus
  }>(() => (
    cachedCatalog
      ? { catalog: cachedCatalog, status: 'ready' }
      : { catalog: FALLBACK_DSL_PARAMETER_CATALOG, status: 'loading' }
  ))
  const [attempt, setAttempt] = useState(0)
  const ready = state.status === 'ready'
  useEffect(() => {
    if (ready) return undefined
    let cancelled = false
    void ensureDslParameterCatalog().then(catalog => {
      if (!cancelled) {
        setState(catalog
          ? { catalog, status: 'ready' }
          : { catalog: FALLBACK_DSL_PARAMETER_CATALOG, status: 'failed' })
      }
    })
    return () => { cancelled = true }
  }, [attempt, ready])
  return {
    ...state,
    retry: () => {
      setState({
        catalog: cachedCatalog ?? FALLBACK_DSL_PARAMETER_CATALOG,
        status: 'loading',
      })
      setAttempt(value => value + 1)
    },
  }
}

function normalizeParameterToken(raw: string): string {
  return raw.toLowerCase().replace(/[^a-z0-9]/g, '')
}

export function canonicalParameterType(
  type: string | undefined | null,
  catalog: DslParameterCatalog = cachedCatalog ?? FALLBACK_DSL_PARAMETER_CATALOG,
): string {
  const trimmed = (type ?? '').trim()
  if (!trimmed) return ''
  const normalized = normalizeParameterToken(trimmed)
  if (!normalized) return trimmed
  for (const entry of catalog.types) {
    if (normalizeParameterToken(entry.type) === normalized) {
      return entry.type
    }
    if (entry.aliases?.some(alias => normalizeParameterToken(alias) === normalized)) {
      return entry.type
    }
  }
  return trimmed
}

export function parameterReadsDataset(
  parameter: { type?: string | null; values?: readonly string[] | null } | null | undefined,
  catalog: DslParameterCatalog = cachedCatalog ?? FALLBACK_DSL_PARAMETER_CATALOG,
): boolean {
  if (!parameter) return false
  if ((parameter.values?.length ?? 0) > 0) return false
  const canonical = canonicalParameterType(parameter.type, catalog)
  return canonical === '' || canonical === 'file' || canonical === 'list'
}

export function parameterUsesInlineValues(
  parameter: { type?: string | null; values?: readonly string[] | null } | null | undefined,
  catalog: DslParameterCatalog = cachedCatalog ?? FALLBACK_DSL_PARAMETER_CATALOG,
): boolean {
  if (!parameter || !parameter.values?.length) return false
  const canonical = canonicalParameterType(parameter.type, catalog)
  if (canonical === '' || canonical === 'file' || canonical === 'list') return true
  if (canonical === 'host') return parameter.values.some(value => value.trim() !== '')
  return false
}

export function parameterTypeMeta(
  type: string | undefined | null,
  catalog: DslParameterCatalog,
): DslParameterTypeMeta | null {
  const canonical = canonicalParameterType(type, catalog)
  if (!canonical) return null
  return catalog.types.find(entry => entry.type === canonical) ?? null
}

export function parameterFieldsForType(
  type: string | undefined | null,
  catalog: DslParameterCatalog,
): DslParameterFieldMeta[] {
  const canonical = canonicalParameterType(type, catalog)
  if (!canonical) return []
  return catalog.fields.filter(field => field.types.includes(canonical))
}

export function parameterFieldApplies(
  type: string | undefined | null,
  field: string,
  catalog: DslParameterCatalog,
): boolean {
  const canonical = canonicalParameterType(type, catalog)
  if (!canonical) return false
  const meta = catalog.fields.find(candidate => candidate.name === field)
  return Boolean(meta?.types.includes(canonical))
}

export function parameterFieldOptions(
  field: DslParameterFieldMeta,
  type: string | undefined | null,
  catalog: DslParameterCatalog,
): string[] {
  const canonical = canonicalParameterType(type, catalog)
  if (canonical && field.type_options?.[canonical]) {
    return field.type_options[canonical]
  }
  return field.options ?? []
}

function isSetParameterValue(value: unknown, kind?: DslParameterFieldKind): boolean {
  if (value === undefined || value === null || value === '' || value === false) {
    return false
  }
  if (value === 0 && kind !== 'optional_int64') {
    return false
  }
  if (Array.isArray(value) && value.length === 0) {
    return false
  }
  return true
}

export function inapplicableParameterFields(
  parameter: Record<string, unknown>,
  catalog: DslParameterCatalog,
): DslParameterFieldMeta[] {
  const rawType = typeof parameter.type === 'string' ? parameter.type : ''
  const meta = parameterTypeMeta(rawType, catalog)
  if (!meta) return []
  return catalog.fields.filter(field => {
    if (field.types.includes(meta.type)) return false
    const value = parameter[field.name]
    if (!isSetParameterValue(value, field.kind)) return false
    const inertDefault = PARAMETER_INERT_DEFAULTS[field.name]
    if (inertDefault !== undefined && value === inertDefault) return false
    return true
  })
}

export function pruneParameterForType<T extends { name: string; type: string }>(
  parameter: T,
  catalog: DslParameterCatalog,
): T {
  const typeMeta = parameterTypeMeta(parameter.type, catalog)
  const fieldsByName = new Map(catalog.fields.map(field => [field.name, field]))
  const next: Record<string, unknown> = {}
  for (const [key, value] of Object.entries(parameter as Record<string, unknown>)) {
    if (key === 'name' || key === 'type') {
      next[key] = value
      continue
    }
    if (value === undefined || value === null || value === '' || (Array.isArray(value) && value.length === 0)) {
      continue
    }
    const fieldMeta = fieldsByName.get(key)
    if (fieldMeta && typeMeta && !fieldMeta.types.includes(typeMeta.type)) {
      continue
    }
    next[key] = value
  }
  return next as T
}
