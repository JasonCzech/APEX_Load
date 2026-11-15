import type { ScriptDefinition } from '../types/scripts'
import { dataSourceColumns } from './inlineDataCodec'
import { usesTableSteps, type DataAliasUsage } from './scriptDataUsageModel'
import { DEFAULT_REPLAY_OPTIONS } from './scriptEditorState'
import { parseReplayVariablesText } from './scriptEditorUtils'

export interface SessionVariableRow {
  id: number
  name: string
  value: string
}

/** The rows of a variables text, in key order; null when it is not a JSON object. */
export function rowsFromVariablesText(text: string): SessionVariableRow[] | null {
  let parsed: Record<string, string> | undefined
  try {
    parsed = parseReplayVariablesText(text)
  } catch {
    return null
  }
  if (!parsed) return []
  return Object.entries(parsed).map(([name, value], index) => ({
    id: index + 1,
    name,
    value,
  }))
}

/** Why a row is not sent, by row id; rows without an entry are sent (unless wholly blank). */
export function sessionVariableProblems(rows: readonly SessionVariableRow[]): Record<number, string> {
  const problems: Record<number, string> = {}
  const seen = new Set<string>()
  for (const row of rows) {
    const trimmed = row.name.trim()
    if (!trimmed) {
      if (row.value !== '') {
        problems[row.id] = 'Name this variable. It is not sent without a name.'
      }
      continue
    }
    if (seen.has(trimmed)) {
      problems[row.id] = 'Another variable already has this name. This row is not sent.'
      continue
    }
    seen.add(trimmed)
  }
  return problems
}

/** The text the debugger sends: only named rows without a problem. */
export function variablesTextFromRows(rows: readonly SessionVariableRow[]): string {
  const problems = sessionVariableProblems(rows)
  const kept = rows.filter(row => row.name.trim() !== '' && !problems[row.id])
  if (kept.length === 0) return DEFAULT_REPLAY_OPTIONS.variablesText
  return JSON.stringify(Object.fromEntries(kept.map(row => [row.name.trim(), row.value])), null, 2)
}

/** Rows with a pasted JSON object merged in (same name: new value; new name: appended); null when the text is not one. */
export function mergeVariablesJson(
  rows: readonly SessionVariableRow[],
  text: string,
  nextId: () => number,
): { rows: SessionVariableRow[]; imported: number } | null {
  if (!text.trim().startsWith('{')) return null
  const incoming = rowsFromVariablesText(text)
  if (!incoming || incoming.length === 0) return null
  const next = rows.map(row => ({ ...row }))
  for (const item of incoming) {
    const trimmed = item.name.trim()
    const existing = trimmed ? next.find(row => row.name.trim() === trimmed) : undefined
    if (existing) {
      existing.value = item.value
    } else {
      next.push({ id: nextId(), name: item.name, value: item.value })
    }
  }
  return { rows: next, imported: incoming.length }
}

/** `data.<dataset>.<column>` for each column a step can read as `{{data.…}}`. */
export function dataOverrideNames(script: ScriptDefinition, usage: readonly DataAliasUsage[]): string[] {
  const result: string[] = []
  const seen = new Set<string>()
  const push = (name: string) => {
    if (seen.has(name)) return
    seen.add(name)
    result.push(name)
  }
  const tableAliases = new Set(
    usage
      .filter(usesTableSteps)
      .map(item => item.alias.trim().toLowerCase())
      .filter(Boolean),
  )
  for (const source of script.data_sources || []) {
    const sourceName = source.name?.trim()
    if (!sourceName || (source.type || '').trim().toLowerCase() === 'file') continue
    if (tableAliases.has(sourceName.toLowerCase())) continue
    for (const column of dataSourceColumns(source)) {
      const col = column.trim()
      if (col) push(`data.${sourceName}.${col}`)
    }
  }
  for (const item of usage) {
    const alias = item.alias.trim()
    if (!alias || item.suppliedByScript || usesTableSteps(item)) continue
    for (const column of item.columns) {
      const col = column.trim()
      if (col) push(`data.${alias}.${col}`)
    }
  }
  return result
}
