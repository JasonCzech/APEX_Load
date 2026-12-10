const encoder = new TextEncoder()

/** Bytes of a string as UTF-8. */
export function utf8Bytes(text: string): number {
  return encoder.encode(text).byteLength
}

/** A character-class range as regex escapes ("\\u0000-\\u0008"), so the source holds no invisible characters. */
function range(from: number, to: number): string {
  const escape = (code: number) => `\\u${code.toString(16).padStart(4, '0')}`
  return from === to ? escape(from) : `${escape(from)}-${escape(to)}`
}

// The characters the compose route's composeCheckText refuses
// (pkg/api/report_compose_snapshot.go): Go's unicode.IsControl (C0 and C1),
// the bidirectional embedding, override, isolate and mark characters, the BOM
// and the Unicode line and paragraph separators. Snapshot text is display
// text, so they are removed here rather than failing the whole compose.
const REMOVED = new RegExp(`[${range(0x00, 0x08)}${range(0x0b, 0x1f)}${range(0x7f, 0x9f)}${range(0x61c, 0x61c)}${range(0x200e, 0x200f)}${range(0x202a, 0x202e)}${range(0x2066, 0x2069)}${range(0xfeff, 0xfeff)}]`, 'g')
/** Line breaks of any kind: a one-line field reads them as spaces. */
const BREAKS = new RegExp(`\\r\\n|[\\r\\n${range(0x2028, 0x2029)}]`, 'g')

function cutToBytes(text: string, maxBytes: number): string {
  if (utf8Bytes(text) <= maxBytes) return text
  let out = ''
  let used = utf8Bytes('…')
  for (const char of text) {
    const size = utf8Bytes(char)
    if (used + size > maxBytes) break
    out += char
    used += size
  }
  return `${out}…`
}

/** Display text the compose route accepts: no refused character, line breaks and tabs as spaces. */
export function cleanText(text: string): string {
  return text.replace(BREAKS, ' ').replace(/\t/g, ' ').replace(REMOVED, '')
}

/**
 * Text cut to at most maxBytes of UTF-8 (whole characters, ending in "…" when
 * cut), cleaned as cleanText does.
 */
export function clipText(text: string, maxBytes: number): string {
  return cutToBytes(cleanText(text), maxBytes)
}

/**
 * Every string of a value cleaned as cleanText does (notes keep "\n"), so no
 * text a card read from the run (a transaction name with a BOM, say) can make
 * the compose route refuse the request.
 */
export function cleanSnapshotText<T>(value: T, key = ''): T {
  if (typeof value === 'string') {
    if (key === 'png_b64' || key === 'svg_b64') return value
    return (key === 'notes' || key === 'note'
      ? value.replace(BREAKS, '\n').replace(/\t/g, ' ').replace(REMOVED, '')
      : cleanText(value)) as T
  }
  if (Array.isArray(value)) return value.map(item => cleanSnapshotText(item, key)) as T
  if (value && typeof value === 'object') {
    return Object.fromEntries(Object.entries(value).map(([name, item]) => [name, cleanSnapshotText(item, name)])) as T
  }
  return value
}

/** A multi-line note: like clipText, but every kind of line break becomes "\n", which a note may hold. */
export function clipNote(text: string, maxBytes: number): string {
  return cutToBytes(text.replace(BREAKS, '\n').replace(/\t/g, ' ').replace(REMOVED, ''), maxBytes)
}

/**
 * Notes that say what a block left out or that its scope differs from the
 * page (a truncated table, a figure the report had no room for, a filter not
 * applied): a block keeps only its first few notes, so these go first.
 */
const PRIORITY_NOTE = /The first [\d,]+ rows are shown|cannot be saved|left out\.$|at most \d|draws the first|Filters rail|first [\d,]+ of [\d,]+/
/** The zone a block's clock times are in ("Times in EST."): next after those. */
const ZONE_NOTE = /(?:^|: )(?:Fault-trend )?[Tt]imes in [^.]*\.$/

/** Notes with the priority ones (PRIORITY_NOTE), then the zone notes, first; each group in its own order. */
export function orderNotes(notes: readonly string[]): string[] {
  const rank = (note: string) => (PRIORITY_NOTE.test(note) ? 0 : ZONE_NOTE.test(note) ? 1 : 2)
  return [0, 1, 2].flatMap(tier => notes.filter(note => rank(note) === tier))
}
