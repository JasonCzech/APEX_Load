import type { EditorState } from '@codemirror/state'
import { syntaxTree } from '@codemirror/language'
import type { SyntaxNode } from '@lezer/common'
import {
  isCredentialLocatorName,
  isSensitiveCredentialPreviewHeader,
  isSensitiveCredentialPreviewName,
} from './credentialPreviewPolicy'

export type DslCursorScope =
  | 'script'
  | 'config_section'
  | 'config'
  | 'action'
  | 'control'
  | 'extractor'
  | 'extractor_scope'
  | 'assertion'
  | 'parameter'
  | 'data_source'

export interface DslCursorContext {
  jsonPath: string[]
  propertyKey: string | null
  stringValue: string | null
  scalarValue?: string | number | boolean | null
  templateToken: string | null
  scope: DslCursorScope
  rootScope?: 'script' | 'action'
  configPath: string | null
  actionTypeHint: string | null
  actionFieldPath: string | null
  sensitiveHint?: boolean
  contextKey: string
}

export interface NormalizedActionFieldTarget {
  lookupScope: string
  lookupKey: string
  topKey?: string
}

const CONTROL_PROMOTED_KEYS = new Set(
  'condition steps else cases default branches concurrency fail_fast count max_iterations for_each do_while expr left op right source var'.split(' '),
)

const ACTION_FIELD_PREFIX_MAP: ReadonlyArray<readonly [string, string, string?]> = [
  ['extractors.scope.', 'extractor_scope'],
  ['extractors.', 'extractor'],
  ['assertions.', 'assertion'],
  ['control.for_each.condition.', 'control', 'condition'],
  ['control.cases.condition.', 'control', 'condition'],
  ['control.for_each.', 'control', 'for_each'],
  ['control.cases.', 'control', 'cases'],
  ['control.branches.', 'control', 'branches'],
  ['control.condition.', 'control', 'condition'],
  ['control.', 'control'],
]

/**
 * Maps dotted action/extractor/assertion/control paths to canonical help-catalog
 * `{ lookupScope, lookupKey }` plus an optional `topKey` parent fallback
 * (e.g. `extractors.dfes.type` -> `{ lookupScope: 'extractor', lookupKey: 'dfes.type', topKey: 'dfes' }`,
 * or `control.branches.name` -> `{ lookupScope: 'control', lookupKey: 'name', topKey: 'branches' }`).
 */
export function normalizeActionFieldTarget(
  fieldPath: string,
  scopeHint = 'action',
): NormalizedActionFieldTarget {
  let lookupScope = scopeHint
  let lookupKey = fieldPath
  let matchedFallbackTopKey: string | undefined
  for (const [prefix, mappedScope, fallbackTopKey] of ACTION_FIELD_PREFIX_MAP) {
    if (fieldPath.startsWith(prefix)) {
      lookupScope = mappedScope
      lookupKey = fieldPath.slice(prefix.length)
      matchedFallbackTopKey = fallbackTopKey
      break
    }
  }
  if (fieldPath.startsWith('params.')) {
    lookupScope = 'action'
  }
  const dotIdx = lookupKey.indexOf('.')
  let topKey: string | undefined
  if (!fieldPath.startsWith('params.')) {
    if (dotIdx > 0) {
      topKey = lookupKey.slice(0, dotIdx)
    } else if (
      matchedFallbackTopKey &&
      !(lookupScope === 'control' && CONTROL_PROMOTED_KEYS.has(lookupKey))
    ) {
      topKey = matchedFallbackTopKey
    }
  }
  return { lookupScope, lookupKey, ...(topKey ? { topKey } : {}) }
}

export function parentConfigPath(configPath: string): string | null {
  const dot = configPath.lastIndexOf('.')
  return dot > 'config.'.length ? configPath.slice(0, dot) : null
}

/**
 * Resolves an exact catalog field for `configPath`, falling back to the nearest
 * enclosing container field when that ancestor is a map, object, or object_list
 * (e.g. `config.http.default_headers.Authorization` -> `config.http.default_headers`,
 * `config.http.default_header_list.value` -> `config.http.default_header_list`).
 */
export function resolveConfigPathWithMapParent<T extends { type: string }>(
  configPath: string,
  lookup: (path: string) => T | undefined,
): { field: T; isDirect: boolean } | undefined {
  const direct = lookup(configPath)
  if (direct) return { field: direct, isDirect: true }
  let cursorPath = parentConfigPath(configPath)
  let hops = 0
  while (cursorPath && hops < 8) {
    hops++
    const ancestor = lookup(cursorPath)
    if (ancestor) {
      if (ancestor.type === 'key_value_map' || ancestor.type === 'object' || ancestor.type === 'object_list') {
        return { field: ancestor, isDirect: false }
      }
      return undefined
    }
    cursorPath = parentConfigPath(cursorPath)
  }
  return undefined
}

const MAX_AST_DEPTH = 64
const MAX_STRING_SLICE = 258
const MAX_OBJECT_SIBLING_SCAN = 32
const TEMPLATE_WINDOW_RADIUS = 96

const SENSITIVE_KEY_FILE_RE = /(?:^|[_-])(?:key_?file|tls_?key|ssh_?key|auth_?key|signing_?key|encryption_?key)$/i
const TOKEN_COUNT_FIELD_RE = /^max_(?:[a-z_]+_)?tokens?$/i

/** Returns the active selection caret (`head`) offset for an HTML textarea. */
export function textareaSelectionHead(el: HTMLTextAreaElement): number {
  return (el.selectionDirection === 'backward' ? el.selectionStart : el.selectionEnd) ?? 0
}

function isSensitiveKeySegment(seg: string, asHeader = false): boolean {
  const s = seg.trim()
  if (!s || isCredentialLocatorName(s) || TOKEN_COUNT_FIELD_RE.test(s)) return false
  return (
    isSensitiveCredentialPreviewName(s) ||
    SENSITIVE_KEY_FILE_RE.test(s) ||
    (asHeader && isSensitiveCredentialPreviewHeader(s))
  )
}

function hasSensitiveAncestor(ancestors: readonly string[]): boolean {
  return ancestors.some((seg, idx) =>
    SENSITIVE_KEY_FILE_RE.test(seg) ||
    isSensitiveCredentialPreviewName(seg) ||
    isSensitiveCredentialPreviewName(ancestors.slice(idx).join('.')),
  )
}

const HEADER_MAP_SEGMENT_RE = /^(?:headers|default_headers)$/i

function isContextLeafCandidate(n: SyntaxNode | null): boolean {
  return Boolean(n && (n.name === 'PropertyName' || n.name === 'String' || n.name === 'Property'))
}

function isSensitiveSegments(segs: readonly string[], isDirectHeader = false): boolean {
  const clean = segs.map(s => s.trim()).filter(Boolean)
  if (clean.length === 0) return false
  const leaf = clean[clean.length - 1]
  for (let i = 0; i < clean.length - 1; i += 1) {
    const seg = clean[i].toLowerCase()
    if ((seg === 'header_list' || seg === 'default_header_list') && clean[i + 1].toLowerCase() === 'value') {
      return true
    }
  }
  if (/^(?:headers?|default_headers?)\.value$/i.test(clean.join('.'))) {
    return true
  }

  const hdrIdx = clean.findIndex((seg, idx) => idx < clean.length - 1 && HEADER_MAP_SEGMENT_RE.test(seg))
  const inHeaderMap = isDirectHeader || hdrIdx >= 0
  const prefixEnd = hdrIdx >= 0 ? hdrIdx : isDirectHeader ? 0 : clean.length - 1
  const ancestors = prefixEnd > 0 ? clean.slice(0, prefixEnd) : []

  if (isCredentialLocatorName(leaf) || TOKEN_COUNT_FIELD_RE.test(leaf)) {
    const preLeafAncestors = clean.slice(0, -1)
    return (
      hasSensitiveAncestor(preLeafAncestors) ||
      (hdrIdx >= 0 && preLeafAncestors.slice(hdrIdx + 1).some(seg => isSensitiveCredentialPreviewHeader(seg)))
    )
  }

  if (inHeaderMap) {
    if (ancestors.length > 0 && hasSensitiveAncestor(ancestors)) {
      return true
    }
    const headerTail = hdrIdx >= 0 ? clean.slice(hdrIdx + 1) : clean
    return headerTail.some((seg, j) =>
      isSensitiveKeySegment(seg, true) ||
      isSensitiveCredentialPreviewName(headerTail.slice(j).join('.')) ||
      isSensitiveCredentialPreviewHeader(headerTail.slice(j).join('.')),
    )
  }

  for (let i = 0; i < clean.length; i += 1) {
    if (SENSITIVE_KEY_FILE_RE.test(clean[i])) return true
    if (isSensitiveCredentialPreviewName(clean.slice(i).join('.'))) return true
  }
  return false
}

/**
 * Classifies credential-bearing field/property/header keys using the shared
 * `credentialPreviewPolicy` rules while leaving non-secret fields like `params.key`,
 * `params.key_name`, `params.partition_key`, `params.vkey`, and `params.max_tokens` visible.
 */
export function isSensitiveFieldKey(fieldPathOrKey: string, isHeaderEntry = false): boolean {
  const raw = fieldPathOrKey.trim()
  if (!raw) return false
  return isHeaderEntry ? isSensitiveSegments([raw], true) : isSensitiveSegments(raw.split('.'), false)
}

function safeUnquoteJsonString(raw: string): string {
  if (!raw.startsWith('"')) return raw
  try {
    const parsed = JSON.parse(raw)
    return typeof parsed === 'string' ? parsed : raw
  } catch {
    return raw.slice(1, raw.endsWith('"') ? -1 : undefined)
  }
}

/**
 * Decodes a JSON string literal and maps a cursor offset measured inside the
 * raw literal (after the opening quote) onto the corresponding offset inside
 * the unescaped string value.
 */
function decodeJsonStringWithCursorOffset(
  rawQuoted: string,
  rawOffsetAfterOpeningQuote: number,
): { value: string; cursorOffset: number } {
  if (!rawQuoted.startsWith('"')) {
    return {
      value: rawQuoted,
      cursorOffset: Math.max(0, Math.min(rawQuoted.length, rawOffsetAfterOpeningQuote)),
    }
  }
  const rawInner = rawQuoted.slice(1, rawQuoted.endsWith('"') ? -1 : undefined)
  const clampedRawOffset = Math.max(0, Math.min(rawInner.length, rawOffsetAfterOpeningQuote))
  try {
    const parsed = JSON.parse(rawQuoted)
    if (typeof parsed !== 'string') {
      return { value: rawQuoted, cursorOffset: clampedRawOffset }
    }
    let rawIdx = 0
    let decodedIdx = 0
    while (rawIdx < rawInner.length && rawIdx < clampedRawOffset) {
      if (rawInner[rawIdx] === '\\' && rawIdx + 1 < rawInner.length) {
        if (
          rawInner[rawIdx + 1] === 'u' &&
          rawIdx + 6 <= rawInner.length &&
          /^[0-9a-fA-F]{4}$/.test(rawInner.slice(rawIdx + 2, rawIdx + 6))
        ) {
          rawIdx += 6
        } else {
          rawIdx += 2
        }
      } else {
        rawIdx += 1
      }
      decodedIdx += 1
    }
    return { value: parsed, cursorOffset: Math.min(parsed.length, decodedIdx) }
  } catch {
    return { value: rawInner, cursorOffset: clampedRawOffset }
  }
}

/** Extracts `{{...}}` enclosing `offsetInSlice`, or a sole `{{...}}` token when unambiguous. */
export function extractTemplateTokenAt(slice: string, offsetInSlice: number, allowSoleMatch = false): string | null {
  if (!slice || slice.length > MAX_STRING_SLICE) return null
  const openIdx = slice.lastIndexOf('{{', offsetInSlice)
  if (openIdx >= 0) {
    const closeIdx = slice.indexOf('}}', openIdx + 2)
    if (closeIdx >= 0 && offsetInSlice <= closeIdx + 2) {
      return slice.slice(openIdx, closeIdx + 2)
    }
  }
  if (allowSoleMatch) {
    const first = slice.indexOf('{{')
    if (first >= 0) {
      const end = slice.indexOf('}}', first + 2)
      if (end > first && slice.indexOf('{{', end + 2) === -1) {
        return slice.slice(first, end + 2)
      }
    }
  }
  return null
}

function readObjectStringSibling(
  state: EditorState,
  objectNode: SyntaxNode,
  targetKey: string,
  failClosedOnError = false,
): string | null {
  let child = objectNode.firstChild
  let scanned = 0
  let nodeHops = 0
  let matchedValue: string | null = null
  let matchCount = 0
  while (child && nodeHops < MAX_OBJECT_SIBLING_SCAN * 4) {
    nodeHops++
    if (child.name === 'Property') {
      if (scanned >= MAX_OBJECT_SIBLING_SCAN) {
        return null
      }
      scanned++
      const nameNode = child.firstChild
      if (nameNode && nameNode.name === 'PropertyName') {
        if (nameNode.to - nameNode.from > MAX_STRING_SLICE) {
          return null
        }
        const key = safeUnquoteJsonString(state.sliceDoc(nameNode.from, nameNode.to))
        if (key === targetKey) {
          matchCount++
          if (matchCount > 1) {
            // Duplicate sibling keys violate unambiguous lookup; fail closed.
            return null
          }
          const valNode = child.lastChild
          if (valNode && valNode.name === 'String' && valNode.to - valNode.from <= 128) {
            matchedValue = safeUnquoteJsonString(state.sliceDoc(valNode.from, valNode.to))
          } else {
            return null
          }
        }
      }
    } else if (failClosedOnError && child.type.isError) {
      return null
    }
    child = child.nextSibling
  }
  // If sibling node hop limit was hit without exhausting all children, fail closed.
  if (child !== null) return null
  return matchedValue
}

function readActionTypeSibling(state: EditorState, actionObjectNode: SyntaxNode): string | null {
  return readObjectStringSibling(state, actionObjectNode, 'type')
}

function isActionSegmentBoundary(segment: string): boolean {
  return segment === 'steps' || segment === 'else' || segment === 'default' || segment === 'requests' || segment === 'actions' || segment === 'init' || segment === 'teardown'
}

function cleanArraySegs(segs: readonly string[], start = 0): string[] {
  return segs.slice(start).filter(seg => seg !== '[]')
}

function buildDslCursorContext(
  jsonPath: string[],
  rootScope: 'script' | 'action',
  stringValue: string | null,
  scalarValue: string | number | boolean | null | undefined,
  templateToken: string | null,
  actionTypeHint: string | null,
  headerNameHint?: string | null,
): DslCursorContext | null {
  if (jsonPath.length === 0 && !templateToken) return null

  const normalizedPath =
    rootScope === 'script' && jsonPath[0] === 'script' && jsonPath.length > 1
      ? jsonPath.slice(1)
      : jsonPath

  let propertyKey = [...normalizedPath].reverse().find(seg => seg !== '[]') ?? null
  let effectiveStringValue = stringValue
  let effectiveScalarValue = scalarValue
  let scope: DslCursorScope = rootScope === 'action' ? 'action' : 'script'
  let configPath: string | null = null
  let actionFieldPath: string | null = null

  // Normalize relative segments inside the nearest enclosing object role.
  if (rootScope === 'script' && normalizedPath[0] === 'config') {
    const cleanConfigSegs = cleanArraySegs(normalizedPath, 1)
    if (cleanConfigSegs.length === 0) {
      scope = 'script'
    } else {
      scope = cleanConfigSegs.length === 1 && isSectionOnlyKey(cleanConfigSegs[0]) ? 'config_section' : 'config'
      configPath = `config.${cleanConfigSegs.join('.')}`
    }
  } else if (rootScope === 'script' && (normalizedPath[0] === 'parameters' || normalizedPath[0] === 'data_sources')) {
    const subSegs = cleanArraySegs(normalizedPath, 1)
    if (subSegs.length === 0) {
      scope = 'script'
    } else {
      scope = normalizedPath[0] === 'parameters' ? 'parameter' : 'data_source'
      if (subSegs.length > 1) {
        propertyKey = subSegs[0]
        effectiveStringValue = null
        effectiveScalarValue = undefined
      }
    }
  } else if (
    rootScope === 'action' ||
    normalizedPath[0] === 'actions' ||
    normalizedPath[0] === 'init' ||
    normalizedPath[0] === 'teardown' ||
    normalizedPath[0] === 'extractors' ||
    normalizedPath[0] === 'assertions' ||
    normalizedPath[0] === 'control' ||
    normalizedPath[0] === 'params'
  ) {
    // Strip the outermost `[actions|init|teardown, []]` to find segments relative to the innermost enclosing action.
    const startsAtPhaseBoundary =
      normalizedPath[0] === 'actions' || normalizedPath[0] === 'init' || normalizedPath[0] === 'teardown'
    const actionSegs = extractInnermostActionSegments(
      rootScope === 'action' || !startsAtPhaseBoundary
        ? normalizedPath
        : normalizedPath.slice(normalizedPath[1] === '[]' ? 2 : 1),
    )
    if (actionSegs.length === 0) {
      scope = rootScope === 'action' ? 'action' : 'script'
    } else if (actionSegs[0] === 'extractors') {
      const scopeIdx = actionSegs.indexOf('scope')
      const scopeSubSegs = scopeIdx >= 0 ? cleanArraySegs(actionSegs, scopeIdx + 1) : []
      if (scopeIdx >= 0 && scopeSubSegs.length > 0) {
        scope = 'extractor_scope'
        actionFieldPath = scopeSubSegs.join('.')
      } else {
        const keySegs = cleanArraySegs(actionSegs, 1)
        scope = keySegs.length > 0 ? 'extractor' : 'action'
        actionFieldPath = keySegs.length > 0 ? `extractors.${keySegs.join('.')}` : 'extractors'
      }
    } else if (actionSegs[0] === 'assertions') {
      const keySegs = cleanArraySegs(actionSegs, 1)
      scope = keySegs.length > 0 ? 'assertion' : 'action'
      actionFieldPath = keySegs.length > 0 ? `assertions.${keySegs.join('.')}` : 'assertions'
    } else if (actionSegs[0] === 'think_time') {
      const ttSegs = cleanArraySegs(actionSegs, 1)
      if (ttSegs.length > 0) {
        scope = 'config'
        configPath = `config.think_time.${ttSegs.join('.')}`
      } else {
        scope = 'action'
      }
      actionFieldPath = ttSegs.length > 0 ? `think_time.${ttSegs.join('.')}` : 'think_time'
    } else if (actionSegs[0] === 'control') {
      const ctrlSegs = cleanArraySegs(actionSegs, 1)
      scope = ctrlSegs.length > 0 ? 'control' : 'action'
      actionFieldPath = ctrlSegs.length > 0 ? `control.${ctrlSegs.join('.')}` : 'control'
    } else if (actionSegs[0] === 'params') {
      scope = 'action'
      const paramSegs = cleanArraySegs(actionSegs, 1)
      actionFieldPath = paramSegs.length > 0 ? `params.${paramSegs.join('.')}` : 'params'
    } else {
      scope = 'action'
      actionFieldPath = cleanArraySegs(actionSegs).join('.')
    }
  } else {
    scope = 'script'
    const rootSegs = cleanArraySegs(normalizedPath)
    if (rootSegs.length > 1) {
      propertyKey = rootSegs[0]
      effectiveStringValue = null
      effectiveScalarValue = undefined
    }
  }

  const cleanPathSegs = cleanArraySegs(normalizedPath)
  const parentKey = cleanPathSegs.length >= 2 ? cleanPathSegs[cleanPathSegs.length - 2] : ''
  const isHeaderEntry = parentKey === 'headers' || parentKey === 'default_headers'
  let sensitiveHint: boolean | undefined
  if ((parentKey === 'header_list' || parentKey === 'default_header_list') && propertyKey === 'value') {
    // Fail closed if sibling header name is absent/unknown (e.g. partial edits or fallback mode).
    const ancestorsBeforeList = cleanPathSegs.slice(0, -2)
    sensitiveHint =
      (ancestorsBeforeList.length > 0 && isSensitiveSegments(ancestorsBeforeList, false)) ||
      (typeof headerNameHint === 'string' && headerNameHint.trim()
        ? isSensitiveFieldKey(headerNameHint, true)
        : true)
  } else if (cleanPathSegs.length > 0) {
    sensitiveHint = isSensitiveSegments(cleanPathSegs, isHeaderEntry)
  }

  let scalarFingerprint = ''
  if (effectiveScalarValue !== undefined) {
    if (sensitiveHint) {
      scalarFingerprint =
        effectiveScalarValue === '' || effectiveScalarValue === null
          ? 'redacted:empty'
          : 'redacted:set'
    } else if (typeof effectiveScalarValue === 'string') {
      scalarFingerprint =
        effectiveScalarValue.length <= 64
          ? `s:${effectiveScalarValue}`
          : `s:${effectiveScalarValue.length}:${effectiveScalarValue.slice(0, 48)}..${effectiveScalarValue.slice(-16)}`
    } else {
      scalarFingerprint = `${typeof effectiveScalarValue}:${String(effectiveScalarValue)}`
    }
  }

  const contextKey = [
    scope,
    propertyKey ?? '',
    configPath ?? '',
    actionTypeHint ?? '',
    actionFieldPath ?? '',
    templateToken ?? '',
    scalarFingerprint,
  ].join('|')

  return {
    jsonPath,
    propertyKey,
    stringValue: effectiveStringValue,
    ...(effectiveScalarValue !== undefined ? { scalarValue: effectiveScalarValue } : {}),
    templateToken,
    scope,
    rootScope,
    configPath,
    actionTypeHint,
    actionFieldPath,
    ...(sensitiveHint !== undefined ? { sensitiveHint } : {}),
    contextKey,
  }
}

const KNOWN_CONFIG_SECTIONS = new Set(
  'native_services jmeter sampler_schedules think_time pacing http web_runtime websocket grpc java_http java_vuser soap database network appium browser browser_emulation sapgui jms kafka eventhubs error_handling results run_logic observability log'.split(' '),
)

function isSectionOnlyKey(key: string): boolean {
  return KNOWN_CONFIG_SECTIONS.has(key)
}

function findInnermostActionSegmentStart(segs: string[]): number {
  let startIdx = 0
  for (let i = 0; i < segs.length - 1; i++) {
    if (segs[i] === '[]' && i > 0 && isActionSegmentBoundary(segs[i - 1])) {
      startIdx = i + 1
    } else if (segs[i] === 'request' && i > 0 && segs[i - 1] === 'params') {
      startIdx = i + 1
    }
  }
  return startIdx
}

/** Handles nested control_if/switch/loop/parallel or http_async_start/http_sequence steps cleanly. */
function extractInnermostActionSegments(segs: string[]): string[] {
  return segs.slice(findInnermostActionSegmentStart(segs))
}

/**
 * Returns true when `cursor` addresses a top-level property of the currently
 * selected outline action (not full-script JSON and not a nested child step inside
 * `steps`/`else`/`default`/`params.request(s)`).
 */
export function cursorOwnsOuterSelectedAction(
  cursor: Pick<DslCursorContext, 'rootScope' | 'jsonPath'>,
): boolean {
  return cursor.rootScope !== 'script' && findInnermostActionSegmentStart(cursor.jsonPath) === 0
}

/**
 * Resolves the DSL keyword/config/template context at `pos` using the Lezer
 * JSON syntax tree in strictly O(depth) time. Safe on 3.7+ MB scripts.
 */
export function resolveDslCursorContextFromTree(
  state: EditorState,
  pos: number,
  rootScope: 'script' | 'action' = 'script',
): DslCursorContext | null {
  const tree = syntaxTree(state)
  let leaf = tree.resolveInner(pos, -1)
  if (!isContextLeafCandidate(leaf)) {
    const rightLeaf = tree.resolveInner(pos, 1)
    if (isContextLeafCandidate(rightLeaf)) {
      leaf = rightLeaf
    }
  }

  let stringValue: string | null = null
  let templateToken: string | null = null

  if (leaf && leaf.name === 'String' && leaf.to - leaf.from <= MAX_STRING_SLICE) {
    const rawStr = state.sliceDoc(leaf.from, leaf.to)
    const decoded = decodeJsonStringWithCursorOffset(rawStr, pos - (leaf.from + 1))
    stringValue = decoded.value
    templateToken = extractTemplateTokenAt(decoded.value, decoded.cursorOffset, true)
  } else {
    // Check bounded window around cursor for incomplete edits containing {{...}}
    const winStart = Math.max(0, pos - TEMPLATE_WINDOW_RADIUS)
    const winEnd = Math.min(state.doc.length, pos + TEMPLATE_WINDOW_RADIUS)
    const windowSlice = state.sliceDoc(winStart, winEnd)
    templateToken = extractTemplateTokenAt(windowSlice, pos - winStart, false)
  }

  const pathReversed: string[] = []
  let actionTypeHint: string | null = null
  let scalarValue: string | number | boolean | null | undefined
  let sawInnermostProperty = false
  let cur: SyntaxNode | null = leaf
  let hops = 0
  let candidateObjectNode: SyntaxNode | null = null
  let innermostObjectNode: SyntaxNode | null = null

  while (cur && hops < MAX_AST_DEPTH) {
    hops++
    if (cur.name === 'Property') {
      const nameNode = cur.firstChild
      if (!sawInnermostProperty) {
        sawInnermostProperty = true
        const valNode = cur.lastChild
        if (valNode && valNode !== nameNode) {
          if (valNode.name === 'String' && valNode.to - valNode.from <= MAX_STRING_SLICE) {
            scalarValue = safeUnquoteJsonString(state.sliceDoc(valNode.from, valNode.to))
          } else if (valNode.name === 'Number' && valNode.to - valNode.from <= 64) {
            const parsed = Number(state.sliceDoc(valNode.from, valNode.to))
            if (Number.isFinite(parsed)) scalarValue = parsed
          } else if (valNode.name === 'True') {
            scalarValue = true
          } else if (valNode.name === 'False') {
            scalarValue = false
          } else if (valNode.name === 'Null') {
            scalarValue = null
          }
        }
      }
      if (nameNode && nameNode.name === 'PropertyName') {
        if (nameNode.to - nameNode.from > MAX_STRING_SLICE) {
          return null
        }
        const keyName = safeUnquoteJsonString(state.sliceDoc(nameNode.from, nameNode.to))
        pathReversed.push(keyName)
        if (!actionTypeHint && (isActionSegmentBoundary(keyName) || keyName === 'request') && candidateObjectNode) {
          actionTypeHint = readActionTypeSibling(state, candidateObjectNode)
        }
      }
    } else if (cur.name === 'Array') {
      pathReversed.push('[]')
    } else if (cur.name === 'Object') {
      if (!innermostObjectNode) {
        innermostObjectNode = cur
      }
      if (
        cur.parent &&
        (cur.parent.name === 'Array' || cur.parent.name === 'Property' || (rootScope === 'action' && cur.parent.name === 'JsonText'))
      ) {
        candidateObjectNode = cur
      }
    }
    cur = cur.parent
  }

  if (rootScope === 'action' && !actionTypeHint && candidateObjectNode) {
    actionTypeHint = readActionTypeSibling(state, candidateObjectNode)
  }

  const jsonPath = pathReversed.reverse()
  const cleanJsonSegs = cleanArraySegs(jsonPath)
  const tailKey = cleanJsonSegs[cleanJsonSegs.length - 1]
  const containerKey = cleanJsonSegs.length >= 2 ? cleanJsonSegs[cleanJsonSegs.length - 2] : ''
  const headerNameHint =
    innermostObjectNode &&
    tailKey === 'value' &&
    (containerKey === 'header_list' || containerKey === 'default_header_list')
      ? readObjectStringSibling(state, innermostObjectNode, 'name', true)
      : undefined

  return buildDslCursorContext(
    jsonPath,
    rootScope,
    stringValue,
    scalarValue,
    templateToken,
    actionTypeHint,
    headerNameHint,
  )
}

/**
 * Lightweight bounded fallback used for plain `<textarea>` editors (e.g. JSDOM
 * unit tests) when CodeMirror is not mounted. Scans at most ~4 KiB around `pos`.
 */
export function resolveDslCursorContextFallback(
  text: string,
  pos: number,
  rootScope: 'script' | 'action' = 'script',
): DslCursorContext | null {
  if (!text) return null
  const clamped = Math.max(0, Math.min(text.length, pos))
  const winStart = Math.max(0, clamped - 8192)
  const winEnd = Math.min(text.length, clamped + 8192)
  const slice = text.slice(winStart, winEnd)
  const localPos = clamped - winStart

  const templateWinStart = Math.max(0, localPos - TEMPLATE_WINDOW_RADIUS)
  const templateWinEnd = Math.min(slice.length, localPos + TEMPLATE_WINDOW_RADIUS)
  const templateToken = extractTemplateTokenAt(
    slice.slice(templateWinStart, templateWinEnd),
    localPos - templateWinStart,
    false,
  )

  // Find current line property key (`"key": value`)
  const lineStart = slice.lastIndexOf('\n', localPos - 1) + 1
  const lineEndRaw = slice.indexOf('\n', localPos)
  const lineEnd = lineEndRaw === -1 ? slice.length : lineEndRaw
  const line = slice.slice(lineStart, lineEnd)
  const keyMatch = /^\s*("(?:[^"\\]|\\.)*")\s*:(\s*)(.*)$/.exec(line)
  if (keyMatch && keyMatch[1].length > MAX_STRING_SLICE) return null
  const propertyKey = keyMatch ? safeUnquoteJsonString(keyMatch[1]) : null

  let stringValue: string | null = null
  let scalarValue: string | number | boolean | null | undefined
  let soleTpl = templateToken
  if (keyMatch) {
    const valOffsetInLine = line.length - keyMatch[3].length
    const valRaw = keyMatch[3]
    const strMatch = /^("(?:[^"\\]|\\.)*")(?:\s*,)?\s*$/.exec(valRaw)
    if (strMatch && strMatch[1].length <= MAX_STRING_SLICE) {
      const colInLine = localPos - lineStart
      const decoded = decodeJsonStringWithCursorOffset(strMatch[1], colInLine - valOffsetInLine - 1)
      stringValue = decoded.value
      scalarValue = decoded.value
      if (!soleTpl && colInLine >= valOffsetInLine && colInLine <= valOffsetInLine + strMatch[1].length) {
        soleTpl = extractTemplateTokenAt(
          decoded.value,
          decoded.cursorOffset,
          true,
        )
      }
    } else {
      const primitiveMatch = /^(true|false|null|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)(?:\s*,)?\s*$/.exec(valRaw)
      if (primitiveMatch) {
        const tok = primitiveMatch[1]
        if (tok === 'true') scalarValue = true
        else if (tok === 'false') scalarValue = false
        else if (tok === 'null') scalarValue = null
        else {
          const parsed = Number(tok)
          if (Number.isFinite(parsed)) scalarValue = parsed
        }
      }
    }
  }

  // Infer immediate parent section keys above current line inside bounded window
  const before = slice.slice(0, lineStart)
  const stack: Array<{ key: string | null; isArray: boolean }> = []
  const tokenRe = /"([^"\\]*(?:\\.[^"\\]*)*)"(\s*:\s*([[{])?)?|([{}[\]])/g
  let m: RegExpExecArray | null
  let pendingKey: string | null = null
  while ((m = tokenRe.exec(before)) !== null) {
    if (m[1] !== undefined) {
      if (m[2]) {
        const ch = m[3]
        if (ch === '{') {
          stack.push({ key: m[1], isArray: false })
          pendingKey = null
        } else if (ch === '[') {
          stack.push({ key: m[1], isArray: true })
          pendingKey = null
        } else {
          pendingKey = m[1]
        }
      } else {
        // Non-key string literal (value or array element): consume any braces inside cleanly.
        pendingKey = null
      }
    } else if (m[4] === '{') {
      stack.push({ key: pendingKey, isArray: false })
      pendingKey = null
    } else if (m[4] === '[') {
      stack.push({ key: pendingKey, isArray: true })
      pendingKey = null
    } else if (m[4] === '}' || m[4] === ']') {
      stack.pop()
      pendingKey = null
    }
  }

  const jsonPath: string[] = []
  for (const frame of stack) {
    if (frame.key) jsonPath.push(frame.key)
    if (frame.isArray) jsonPath.push('[]')
  }
  if (propertyKey) jsonPath.push(propertyKey)

  return buildDslCursorContext(jsonPath, rootScope, stringValue, scalarValue, soleTpl, null)
}
