import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { secureThreeUUIDs } from '../scripts/three-uuid.mjs'

const id = '/node_modules/three/build/three.core.js'
const source = readFileSync(new URL('..' + id, import.meta.url), 'utf8')

describe('Three.js production UUIDs', () => {
  it('changes only the UUID random words in the installed Three.js core', () => {
    const output = secureThreeUUIDs(source, id)!
    const start = source.indexOf('function generateUUID()')
    const end = 'const uuid ='
    expect(output.slice(0, start)).toBe(source.slice(0, start))
    const generator = output.slice(start, output.indexOf(end, start))
    expect(generator).toContain('globalThis.crypto.getRandomValues(new Uint32Array(4))')
    expect(generator).not.toContain('Math.random')
    expect(output.slice(output.indexOf(end, start))).toBe(source.slice(source.indexOf(end, start)))
  })

  it('ignores other modules and fails on unexpected generator changes', () => {
    expect(secureThreeUUIDs(source, '/src/three/build/three.core.js')).toBeUndefined()
    expect(() => secureThreeUUIDs('', id)).toThrow('UUID implementation changed')
    expect(() => secureThreeUUIDs(source.replace('const d3 = Math.random()', 'const d3 = other()'), id)).toThrow('UUID implementation changed')
  })
})
