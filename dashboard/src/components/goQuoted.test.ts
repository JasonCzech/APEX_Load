import { describe, expect, it } from 'vitest'

import { readGoQuoted } from './goQuoted'

describe('readGoQuoted', () => {
  it('reads back the names the controller quotes with Go %q', () => {
    // Each name with the quoting Go's %q gives it (confirmed with fmt.Printf("%q")).
    const cases: Array<[string, string]> = [
      ['Customers ', String.raw`"Customers "`],
      ['Cust"om\\ers', String.raw`"Cust\"om\\ers"`],
      ['a\u200bb\u2028c\ufeffd\u3000e\ue000f\u{e0001}g\u00a0h\u00ad', String.raw`"a\u200bb\u2028c\ufeffd\u3000e\ue000f\U000e0001g\u00a0h\u00ad"`],
      ['Zoë\tx\x01', '"Zoë\\tx\\x01"'],
    ]
    for (const [name, quoted] of cases) expect(readGoQuoted(quoted, 0)).toEqual({ value: name, end: quoted.length })
    expect(readGoQuoted(String.raw`"unterminated`, 0)).toBeNull()
    // Go writes a byte of invalid UTF-8 as \xNN; its JSON carries each as U+FFFD.
    expect(readGoQuoted(String.raw`"a\xff\xfeb\x7f"`, 0)?.value).toBe('a��b\x7f')
  })
})
