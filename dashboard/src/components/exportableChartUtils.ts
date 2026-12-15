export interface ChartExportColumn<T> {
  key: string
  label: string
  value: (row: T) => unknown
}

export interface ChartCSVLimits {
  maxRows?: number
  maxColumns?: number
  maxBytes?: number
}

const DEFAULT_MAX_ROWS = 100_000
const DEFAULT_MAX_COLUMNS = 256
const DEFAULT_MAX_BYTES = 16 * 1024 * 1024

function csvCell(value: unknown): string {
  if (value === null || value === undefined || typeof value === 'number' && !Number.isFinite(value)) return ''
  let text = typeof value === 'object' ? JSON.stringify(value) : String(value)
  if (typeof value === 'string' && /^[\s\uFEFF]*[=+\-@]/.test(text)) {
    text = `'${text}`
  }
  return `"${text.replace(/"/g, '""')}"`
}

export function buildChartCSV<T>(rows: readonly T[], columns: readonly ChartExportColumn<T>[], limits: ChartCSVLimits = {}): string {
  const maxRows = limits.maxRows ?? DEFAULT_MAX_ROWS
  const maxColumns = limits.maxColumns ?? DEFAULT_MAX_COLUMNS
  const maxBytes = limits.maxBytes ?? DEFAULT_MAX_BYTES
  if (rows.length > maxRows) throw new Error(`Chart CSV export exceeds the ${maxRows} row limit.`)
  if (columns.length > maxColumns) throw new Error(`Chart CSV export exceeds the ${maxColumns} column limit.`)

  const encoder = new TextEncoder()
  const lines: string[] = []
  let bytes = encoder.encode('\uFEFF').byteLength
  const append = (line: string) => {
    bytes += encoder.encode(`${line}\r\n`).byteLength
    if (bytes > maxBytes) throw new Error(`Chart CSV export exceeds the ${maxBytes} byte limit.`)
    lines.push(line)
  }
  append(columns.map(column => csvCell(column.label)).join(','))
  for (const row of rows) append(columns.map(column => csvCell(column.value(row))).join(','))
  return `\uFEFF${lines.join('\r\n')}\r\n`
}

export interface ChartSVGOptions {
  width?: number
  height?: number
  backgroundFill?: string
}

const SVG_STYLE_PROPERTIES = [
  'fill',
  'fill-opacity',
  'stroke',
  'stroke-opacity',
  'stroke-width',
  'stroke-dasharray',
  'color',
  'font-family',
  'font-size',
  'font-weight',
  'opacity',
  'stop-color',
  'stop-opacity',
] as const

const SVG_VAR_ATTRIBUTES = [
  'fill',
  'fill-opacity',
  'stroke',
  'stroke-opacity',
  'stroke-width',
  'stroke-dasharray',
  'color',
  'opacity',
  'stop-color',
  'stop-opacity',
] as const

function parseCssVarCall(input: string, start: number): { variable: string; fallback?: string; nextIndex: number } | null {
  if (!input.startsWith('var(', start)) return null
  let index = start + 4
  let depth = 1
  let commaIndex = -1
  while (index < input.length && depth > 0) {
    const ch = input[index]
    if (ch === '(') {
      depth += 1
    } else if (ch === ')') {
      depth -= 1
      if (depth === 0) break
    } else if (ch === ',' && depth === 1 && commaIndex === -1) {
      commaIndex = index
    }
    index += 1
  }
  if (depth !== 0) return null
  const innerEnd = index
  const variable = (commaIndex === -1 ? input.slice(start + 4, innerEnd) : input.slice(start + 4, commaIndex)).trim()
  if (!variable.startsWith('--')) return null
  const fallback = commaIndex === -1 ? undefined : input.slice(commaIndex + 1, innerEnd).trim()
  return { variable, fallback, nextIndex: innerEnd + 1 }
}

/** Resolve CSS custom properties recursively, handling chained aliases and nested var() fallbacks. */
export function resolveCssVariables(
  value: string,
  elementStyles?: CSSStyleDeclaration,
  rootStyles?: CSSStyleDeclaration,
  depth = 0,
): string {
  if (!value.includes('var(') || depth > 8) return value
  const root = rootStyles ?? (typeof document !== 'undefined' && document.documentElement ? window.getComputedStyle(document.documentElement) : undefined)
  let out = ''
  let cursor = 0
  while (cursor < value.length) {
    const varStart = value.indexOf('var(', cursor)
    if (varStart === -1) {
      out += value.slice(cursor)
      break
    }
    out += value.slice(cursor, varStart)
    const parsed = parseCssVarCall(value, varStart)
    if (!parsed) {
      out += value.slice(varStart, varStart + 4)
      cursor = varStart + 4
      continue
    }
    const rawProp = elementStyles?.getPropertyValue(parsed.variable).trim()
      || root?.getPropertyValue(parsed.variable).trim()
      || ''
    let replacement = rawProp
      ? (rawProp.includes('var(') ? resolveCssVariables(rawProp, elementStyles, root, depth + 1) : rawProp)
      : ''
    if ((!replacement || replacement.includes('var(')) && parsed.fallback) {
      replacement = resolveCssVariables(parsed.fallback, elementStyles, root, depth + 1)
    }
    out += replacement && !replacement.includes('var(')
      ? replacement
      : value.slice(varStart, parsed.nextIndex)
    cursor = parsed.nextIndex
  }
  return out
}

export function buildChartSVG(
  svg: SVGSVGElement,
  title: string,
  description: string,
  maxBytes = DEFAULT_MAX_BYTES,
  options?: ChartSVGOptions,
): string {
  const originals = [svg, ...svg.querySelectorAll<SVGElement>('*')]
  if (originals.length > 100_000) throw new Error('Chart SVG export exceeds the element limit.')
  const clone = svg.cloneNode(true) as SVGSVGElement
  const copies = [clone, ...clone.querySelectorAll<SVGElement>('*')]
  const rootStyles = window.getComputedStyle(document.documentElement)
  // Resolve theme paints from connected originals before detaching, while retaining local gradients.
  originals.forEach((element, index) => {
    const style = window.getComputedStyle(element)
    const copy = copies[index]
    for (const property of SVG_STYLE_PROPERTIES) {
      const value = style.getPropertyValue(property)
      if (!value) continue
      const resolved = value.includes('var(') ? resolveCssVariables(value, style, rootStyles) : value
      if (resolved && !resolved.includes('var(')) copy.style.setProperty(property, resolved)
    }
    for (const inlineProp of Array.from(copy.style)) {
      const rawInline = copy.style.getPropertyValue(inlineProp)
      if (!rawInline.includes('var(')) continue
      const resolved = resolveCssVariables(rawInline, style, rootStyles)
      if (resolved && !resolved.includes('var(')) {
        copy.style.setProperty(inlineProp, resolved)
      } else {
        copy.style.removeProperty(inlineProp)
      }
    }
    for (const attribute of SVG_VAR_ATTRIBUTES) {
      const rawAttr = copy.getAttribute(attribute)
      if (!rawAttr?.includes('var(')) continue
      const resolved = resolveCssVariables(rawAttr, style, rootStyles)
      if (resolved && !resolved.includes('var(')) copy.setAttribute(attribute, resolved)
    }
  })
  clone.querySelectorAll('script,foreignObject,iframe,object,embed,image,style,animate,animateMotion,animateTransform,set').forEach(element => element.remove())
  for (const element of [clone, ...clone.querySelectorAll('*')]) {
    for (const attribute of [...element.attributes]) {
      const name = attribute.name.toLowerCase()
      const externalURL = [...attribute.value.matchAll(/url\(([^)]*)\)/gi)].some(match => !match[1].trim().replace(/^['"]|['"]$/g, '').startsWith('#'))
      if (name.startsWith('on') || (name === 'href' || name === 'xlink:href') && !attribute.value.startsWith('#') || externalURL || attribute.value.includes('var(')) element.removeAttribute(attribute.name)
    }
  }
  clone.style.removeProperty('display')
  clone.style.removeProperty('visibility')
  clone.setAttribute('xmlns', 'http://www.w3.org/2000/svg')
  clone.setAttribute('role', 'img')
  clone.setAttribute('aria-label', description)
  if (options?.width !== undefined) {
    clone.setAttribute('width', String(options.width))
  } else if (!clone.getAttribute('width') || clone.getAttribute('width') === '100%') {
    clone.setAttribute('width', String(Math.max(1, Math.round(svg.getBoundingClientRect().width || 800))))
  }
  if (options?.height !== undefined) {
    clone.setAttribute('height', String(options.height))
  } else if (!clone.getAttribute('height') || clone.getAttribute('height') === '100%') {
    clone.setAttribute('height', String(Math.max(1, Math.round(svg.getBoundingClientRect().height || 400))))
  }
  if ((options?.width !== undefined || options?.height !== undefined) && !clone.getAttribute('viewBox')) {
    clone.setAttribute('viewBox', `0 0 ${clone.getAttribute('width')} ${clone.getAttribute('height')}`)
  }
  if (options?.backgroundFill) {
    const resolvedBg = options.backgroundFill.includes('var(')
      ? resolveCssVariables(options.backgroundFill, undefined, rootStyles)
      : options.backgroundFill
    const background = document.createElementNS('http://www.w3.org/2000/svg', 'rect')
    background.setAttribute('x', '0')
    background.setAttribute('y', '0')
    background.setAttribute('width', '100%')
    background.setAttribute('height', '100%')
    background.setAttribute('fill', resolvedBg && !resolvedBg.includes('var(') ? resolvedBg : '#ffffff')
    clone.insertBefore(background, clone.firstChild)
  }
  const titleNode = document.createElementNS('http://www.w3.org/2000/svg', 'title')
  titleNode.textContent = title
  const descriptionNode = document.createElementNS('http://www.w3.org/2000/svg', 'desc')
  descriptionNode.textContent = description
  clone.insertBefore(descriptionNode, clone.firstChild)
  clone.insertBefore(titleNode, clone.firstChild)
  const serialized = `<?xml version="1.0" encoding="UTF-8"?>\n${new XMLSerializer().serializeToString(clone)}`
  if (new TextEncoder().encode(serialized).byteLength > maxBytes) {
    throw new Error(`Chart SVG export exceeds the ${maxBytes} byte limit.`)
  }
  return serialized
}
