import { describe, expect, it } from 'vitest'

import { cleanSnapshotText, clipNote, clipText, orderNotes } from './snapshotText'

const char = (code: number) => String.fromCharCode(code)
const BOM = char(0xfeff)
const LINE_SEPARATOR = char(0x2028)
const PARAGRAPH_SEPARATOR = char(0x2029)
const RLO = char(0x202e)

/** The server's rule (composeCheckText): no C0/C1 control, bidi control, BOM or Unicode separator. */
function serverAccepts(value: string, allowNewlines: boolean): boolean {
  for (const ch of value) {
    const code = ch.codePointAt(0)!
    if (ch === '\n' && allowNewlines) continue
    if (code <= 0x1f || (code >= 0x7f && code <= 0x9f)) return false
    if ((code >= 0x202a && code <= 0x202e) || (code >= 0x2066 && code <= 0x2069) || code === 0x200e || code === 0x200f || code === 0x061c) return false
    if (code === 0xfeff || code === 0x2028 || code === 0x2029) return false
  }
  return true
}

describe('snapshot text', () => {
  it('removes what the compose route refuses rather than failing the block', () => {
    const name = `${BOM}Checkout${RLO} step${LINE_SEPARATOR}two${PARAGRAPH_SEPARATOR}three\tfour${char(0)}${char(0x85)}`
    const clean = clipText(name, 512)
    expect(clean).toBe('Checkout step two three four')
    expect(serverAccepts(clean, false)).toBe(true)
  })

  it('keeps a note\'s line breaks, any kind of break becoming "\\n"', () => {
    const note = clipNote(`one\r\ntwo${LINE_SEPARATOR}three${BOM}`, 1024)
    expect(note).toBe('one\ntwo\nthree')
    expect(serverAccepts(note, true)).toBe(true)
  })

  it('cleans every string of a snapshot except its image data', () => {
    const snapshot = cleanSnapshotText({ ref: 'b1', scope: `A${BOM}`, notes: [`x${LINE_SEPARATOR}y`], tables: [{ columns: [{ label: `L${RLO}` }], rows: [[`${BOM}v`]] }], figures: [{ alt: 'a', png_b64: 'iVBOR+/=' }] })
    expect(snapshot).toEqual({ ref: 'b1', scope: 'A', notes: ['x\ny'], tables: [{ columns: [{ label: 'L' }], rows: [['v']] }], figures: [{ alt: 'a', png_b64: 'iVBOR+/=' }] })
  })

  it('cuts by UTF-8 bytes on a whole character', () => {
    const cut = clipText('ééééé', 7)
    expect(new TextEncoder().encode(cut).byteLength).toBeLessThanOrEqual(7)
    expect(cut.endsWith('…')).toBe(true)
  })

  it('puts what a block left out first, whatever its prefix', () => {
    const notes = [
      'Covers the run.',
      'Journeys: The first 200 rows are shown; 12 more are on the page.',
      'This window cannot be saved with the report definition; a later render of it shows the whole run.',
    ]
    expect(orderNotes(notes)).toEqual([notes[1], notes[2], notes[0]])
  })

  it('puts the zone a block\'s times are in after what it left out, before the rest', () => {
    const notes = ['Covers the run.', 'Response times in the window are averages.', 'Times in EST.', 'Fault-trend times in UTC.', 'SOAP: Fault-trend times in GMT+5:30.', 'Faults: The first 50 rows are shown; 10 more are on the page.']
    expect(orderNotes(notes)).toEqual([notes[5], notes[2], notes[3], notes[4], notes[0], notes[1]])
  })
})
