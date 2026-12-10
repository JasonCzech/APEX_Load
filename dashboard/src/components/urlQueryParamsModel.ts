export interface ParsedQueryParam {
  key: string
  value: string
  hasEquals: boolean
  /** Exact original wire slice (`key=value`), preserved byte-for-byte until this entry is edited. */
  raw?: string
}

export interface ParsedTargetQuery {
  basePath: string
  params: ParsedQueryParam[]
  hash: string
}

function walkOutsideTemplates(
  input: string,
  targetChar: string,
  start: number,
  end: number,
  onMatch: (index: number) => boolean | void,
): void {
  let templateDepth = 0
  for (let i = start; i < end; i++) {
    const ch = input[i]
    if (ch === '{' && input[i + 1] === '{') {
      templateDepth++
      i++
    } else if (templateDepth > 0 && ch === '}' && input[i + 1] === '}') {
      templateDepth--
      i++
    } else if (templateDepth === 0 && ch === targetChar && onMatch(i) === false) {
      return
    }
  }
}

/**
 * Finds the first index of `char` at or after `start` (and before `end`) that
 * lies outside `{{...}}` template expressions.
 */
function indexOfOutsideTemplates(input: string, char: string, start = 0, end = input.length): number {
  let found = -1
  walkOutsideTemplates(input, char, start, end, idx => {
    found = idx
    return false
  })
  return found
}

/** Splits `input` on `delimiter` only outside `{{...}}` template spans. */
function splitOutsideTemplates(input: string, delimiter: string): string[] {
  const parts: string[] = []
  let segmentStart = 0
  walkOutsideTemplates(input, delimiter, 0, input.length, idx => {
    parts.push(input.slice(segmentStart, idx))
    segmentStart = idx + 1
  })
  parts.push(input.slice(segmentStart))
  return parts
}

/**
 * Splits a string into alternating literal and `{{...}}` template segments so
 * percent-decoding/encoding never alters DSL template expressions. Tracks nested
 * `{{...}}` symmetrically with `splitOutsideTemplates`.
 */
function splitTemplateSpans(input: string): Array<{ text: string; isTemplate: boolean }> {
  const spans: Array<{ text: string; isTemplate: boolean }> = []
  let literalStart = 0
  let templateStart = -1
  let templateDepth = 0
  for (let i = 0; i < input.length; i++) {
    if (input[i] === '{' && input[i + 1] === '{') {
      if (templateDepth === 0) {
        if (i > literalStart) {
          spans.push({ text: input.slice(literalStart, i), isTemplate: false })
        }
        templateStart = i
      }
      templateDepth++
      i++
      continue
    }
    if (templateDepth > 0 && input[i] === '}' && input[i + 1] === '}') {
      templateDepth--
      if (templateDepth === 0 && templateStart >= 0) {
        spans.push({ text: input.slice(templateStart, i + 2), isTemplate: true })
        templateStart = -1
        literalStart = i + 2
      }
      i++
    }
  }
  const tailStart = templateDepth > 0 && templateStart >= 0 ? templateStart : literalStart
  if (tailStart < input.length) {
    spans.push({ text: input.slice(tailStart), isTemplate: false })
  }
  return spans
}

function safeDecodeLiteral(literal: string): string {
  if (!literal.includes('%')) return literal
  try {
    return decodeURIComponent(literal)
  } catch {
    return literal.replace(/%[0-9A-Fa-f]{2}/g, match => {
      try {
        return decodeURIComponent(match)
      } catch {
        return match
      }
    })
  }
}

function decodePreservingTemplates(raw: string): string {
  return splitTemplateSpans(raw)
    .map(span => (span.isTemplate ? span.text : safeDecodeLiteral(span.text)))
    .join('')
}

/**
 * Encodes query-breaking characters in literal text (`%`, `&`, `=`, `#`, `+`,
 * spaces, control characters) while leaving safe URL path/punctuation (`:`, `/`,
 * `,`, `@`, `-`, `.`, `_`, `~`) readable and keeping `{{...}}` verbatim.
 */
function encodeLiteralQueryPart(literal: string): string {
  return encodeURIComponent(literal).replace(/%(?:3A|2F|2C|40)/gi, match => decodeURIComponent(match))
}

function encodePreservingTemplates(value: string): string {
  return splitTemplateSpans(value)
    .map(span => (span.isTemplate ? span.text : encodeLiteralQueryPart(span.text)))
    .join('')
}

/** Parses `action.target` into base path, query parameter rows, and `#hash` fragment. */
export function parseTargetQueryParams(target: string): ParsedTargetQuery {
  const input = String(target || '')
  const hashIdx = indexOfOutsideTemplates(input, '#')
  const beforeHash = hashIdx === -1 ? input : input.slice(0, hashIdx)
  const hash = hashIdx === -1 ? '' : input.slice(hashIdx)

  const queryIdx = indexOfOutsideTemplates(beforeHash, '?')
  if (queryIdx === -1) {
    return { basePath: beforeHash, params: [], hash }
  }

  const basePath = beforeHash.slice(0, queryIdx)
  const rawQuery = beforeHash.slice(queryIdx + 1)
  if (!rawQuery) {
    return { basePath, params: [], hash }
  }

  const segments = splitOutsideTemplates(rawQuery, '&').filter(segment => segment.length > 0)
  const params: ParsedQueryParam[] = segments.map(segment => {
    const eqIdx = indexOfOutsideTemplates(segment, '=')
    if (eqIdx === -1) {
      return {
        key: decodePreservingTemplates(segment),
        value: '',
        hasEquals: false,
        raw: segment,
      }
    }
    const rawKey = segment.slice(0, eqIdx)
    const rawVal = segment.slice(eqIdx + 1)
    return {
      key: decodePreservingTemplates(rawKey),
      value: decodePreservingTemplates(rawVal),
      hasEquals: true,
      raw: segment,
    }
  })

  return { basePath, params, hash }
}

/**
 * Serializes `basePath`, `params`, and optional `hash` back into `action.target`.
 * Unedited entries (`param.raw !== undefined`) retain their exact original wire
 * representation; edited or added entries preserve `{{...}}` tokens verbatim.
 */
export function serializeTargetQueryParams(
  basePath: string,
  params: readonly ParsedQueryParam[],
  hash = '',
): string {
  const active = params.filter(
    param => param.key !== '' || param.value !== '' || (param.raw !== undefined && param.raw !== ''),
  )
  if (active.length === 0) {
    return `${basePath}${hash}`
  }
  const encoded = active.map(param => {
    if (param.raw !== undefined) return param.raw
    const key = encodePreservingTemplates(param.key)
    if (!param.hasEquals && param.value === '') return key
    return `${key}=${encodePreservingTemplates(param.value)}`
  })
  return `${basePath}?${encoded.join('&')}${hash}`
}
