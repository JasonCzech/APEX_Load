import type { ScriptConfig, ScriptDefinition } from '../types/scripts'

/** Reads a segment sequence of own properties safely (ignoring Object.prototype properties). */
export function readOwnSegments(root: unknown, segments: readonly string[]): unknown {
  if (segments.length === 0) return undefined
  let current: unknown = root
  for (const segment of segments) {
    if (!current || typeof current !== 'object' || Array.isArray(current)) return undefined
    if (!Object.prototype.hasOwnProperty.call(current, segment)) return undefined
    current = (current as Record<string, unknown>)[segment]
  }
  return current
}

/** Reads a dot-separated own-property path safely (ignoring Object.prototype properties). */
export function readOwnPropertyPath(root: unknown, path: string): unknown {
  return path ? readOwnSegments(root, path.split('.')) : undefined
}

/** Reads a nested scalar/object value from script config by dotted config.* path. */
export function readConfigValueAtPath(config: ScriptConfig | undefined, path: string): unknown {
  return readOwnPropertyPath(config, path.replace(/^config\./, ''))
}

/**
 * The script with `value` at the dot-separated `path` (config.http.tls.max_version,
 * goal_config, version). Only the objects on the path are copied, so an edit
 * leaves every other part of the script, and its identity, as it was. A
 * missing or non-object step on the way becomes an empty object.
 */
export function withScriptFieldValue(script: ScriptDefinition, path: string, value: unknown): ScriptDefinition {
  const keys = path.split('.')
  const assign = (node: unknown, depth: number): Record<string, unknown> => {
    const copy: Record<string, unknown> = node && typeof node === 'object' && !Array.isArray(node)
      ? { ...(node as Record<string, unknown>) }
      : {}
    const key = keys[depth]
    copy[key] = depth === keys.length - 1 ? value : assign(copy[key], depth + 1)
    return copy
  }
  return assign(script, 0) as unknown as ScriptDefinition
}
