// Reading back the names the controller quotes with Go's %q in its messages.

const SIMPLE_ESCAPES: Record<string, string> = { a: '\x07', b: '\b', f: '\f', n: '\n', r: '\r', t: '\t', v: '\v', '\\': '\\', '"': '"', "'": "'" }

/**
 * Reads the Go-quoted string literal (as %q writes it) that starts at
 * text[start], a '"': its value and the index just past its closing quote,
 * or null when it is not one. Reading the controller's quoting back, rather
 * than reproducing it, matches every name whatever Go chose to escape.
 */
export function readGoQuoted(text: string, start: number): { value: string; end: number } | null {
  if (text[start] !== '"') return null
  let value = ''
  let index = start + 1
  const hex = (digits: number) => {
    const code = text.slice(index, index + digits)
    if (code.length !== digits || !/^[0-9a-fA-F]+$/.test(code)) return null
    index += digits
    return parseInt(code, 16)
  }
  while (index < text.length) {
    const char = text[index]
    if (char === '"') return { value, end: index + 1 }
    if (char !== '\\') {
      value += char
      index++
      continue
    }
    const kind = text[index + 1]
    index += 2
    if (kind === undefined) return null
    if (SIMPLE_ESCAPES[kind] !== undefined) {
      value += SIMPLE_ESCAPES[kind]
      continue
    }
    if (kind === 'x') {
      const byte = hex(2)
      if (byte === null) return null
      // Go writes \xNN at or above 0x80 only for a byte of invalid UTF-8,
      // and Go's JSON (how the name reached this page) writes each such byte
      // as U+FFFD: read it the same way, one per byte.
      value += byte < 0x80 ? String.fromCharCode(byte) : '\ufffd'
      continue
    }
    if (kind === 'u' || kind === 'U') {
      const code = hex(kind === 'u' ? 4 : 8)
      if (code === null || code > 0x10ffff) return null
      value += String.fromCodePoint(code)
      continue
    }
    if (/[0-7]/.test(kind)) {
      const octal = text.slice(index - 1, index + 2)
      if (!/^[0-7]{3}$/.test(octal)) return null
      index += 2
      value += String.fromCharCode(parseInt(octal, 8))
      continue
    }
    return null
  }
  return null
}
