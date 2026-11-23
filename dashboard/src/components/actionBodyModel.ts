import type { ScriptActionDefinition, ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { referenceColumns, type LinkedColumns } from './referenceScopeModel'

export function bodyLanguage(action: ScriptActionDefinition): 'json' | 'xml' | 'text' {
  if (action.body_encoding) return 'text'
  const contentType = [...Object.entries(action.headers || {}), ...(action.header_list || []).map(h => [h.name, h.value])].find(([name]) => name.toLowerCase() === 'content-type')?.[1] || ''
  if (/json/i.test(contentType) || /^\s*(?:\[|{)/.test(action.body || '')) return 'json'
  if (/xml/i.test(contentType) || /^\s*</.test(action.body || '')) return 'xml'
  return 'text'
}

export function bodyTemplateReferences(body: string) {
  return Array.from(new Set(Array.from(body.matchAll(/{{\s*([^}]+?)\s*}}/g), m => m[1])))
}

const templateExprCache = new WeakMap<object, string[]>()

function collectTemplateExpressions(value: unknown, out: Set<string>): void {
  if (typeof value === 'string') {
    if (!value.includes('{{')) return
    for (const match of value.matchAll(/{{\s*([^}]+?)\s*}}/g)) {
      if (match[1]) out.add(match[1])
    }
    return
  }
  if (!value || typeof value !== 'object') return
  if (Array.isArray(value)) {
    for (let i = 0; i < value.length; i++) collectTemplateExpressions(value[i], out)
    return
  }
  const record = value as Record<string, unknown>
  for (const key of Object.keys(record)) {
    if (key.includes('{{')) collectTemplateExpressions(key, out)
    collectTemplateExpressions(record[key], out)
  }
}

function cachedTemplateExpressionsForNode(node: unknown): string[] {
  if (!node || typeof node !== 'object') return []
  const cached = templateExprCache.get(node)
  if (cached) return cached
  const out = new Set<string>()
  collectTemplateExpressions(node, out)
  const list = Array.from(out)
  templateExprCache.set(node, list)
  return list
}

/**
 * Collects all `{{expr}}` template expressions from a script (or fallback
 * action) structurally without multi-MB `JSON.stringify`, memoizing unchanged
 * actions and config objects in a `WeakMap`.
 */
export function scriptBodyTemplateReferences(script: ScriptDefinition | undefined, action: ScriptActionDefinition): string[] {
  if (!script) return cachedTemplateExpressionsForNode(action)
  const out = new Set<string>()
  for (const expr of cachedTemplateExpressionsForNode(script.config)) out.add(expr)
  for (const list of [script.init, script.actions, script.teardown]) {
    for (const entry of list || []) {
      for (const expr of cachedTemplateExpressionsForNode(entry)) out.add(expr)
    }
  }
  return Array.from(out)
}

/** `data.<dataset>.<column>` for every dataset column; a link uses its data pool's columns now when known. */
export function dataColumnReferences(sources: ScriptDataSource[] | undefined, linkedColumns?: LinkedColumns): string[] {
  return (sources || []).flatMap(source => referenceColumns(source, linkedColumns).columns.map(column => `data.${source.name}.${column}`))
}

export function extractedBodyReferences(actions: ScriptActionDefinition[]): string[] {
  const names = new Set<string>()
  const visit = (action: ScriptActionDefinition, depth: number) => {
    if (depth > 32) return
    for (const extractor of action.extractors || []) if (extractor.name) names.add(`var.${extractor.name}`)
    const control = action.control
    const requests = action.params?.requests
    const children = [...(control?.steps || []), ...(control?.else || []), ...(control?.default || []), ...(control?.cases || []).flatMap(branch => branch.steps || []), ...(control?.branches || []).flatMap(branch => branch.steps || []), ...(Array.isArray(requests) ? requests.filter(node => node && typeof node === 'object') as ScriptActionDefinition[] : [])]
    for (const child of children) visit(child, depth + 1)
  }
  for (const action of actions) visit(action, 0)
  return [...names]
}
