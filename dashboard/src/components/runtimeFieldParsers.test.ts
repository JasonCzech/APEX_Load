import { describe, expect, it } from 'vitest'

import { formatKeyValues, formatList, inheritLabel, inheritedPlaceholder, parseIntegerInput, parseKeyValues, parseList } from './runtimeFieldParsers'

describe('runtimeFieldParsers', () => {
  it('renders inherited values as placeholders in one format, falling back when unset', () => {
    // Concrete inherited values read "Inherit (<value>)" on every override surface.
    expect(inheritedPlaceholder(30000)).toBe('Inherit (30000)')
    expect(inheritedPlaceholder('mozilla/5.0')).toBe('Inherit (mozilla/5.0)')
    // 0 and false are real inherited values, not "unset".
    expect(inheritedPlaceholder(0)).toBe('Inherit (0)')
    expect(inheritedPlaceholder(false)).toBe('Inherit (false)')
    // undefined/null/'' mean nothing is inherited → the fallback label.
    expect(inheritedPlaceholder(undefined)).toBe('Inherit (not set)')
    expect(inheritedPlaceholder(null)).toBe('Inherit (not set)')
    expect(inheritedPlaceholder('')).toBe('Inherit (not set)')
    expect(inheritedPlaceholder(undefined, 'Inherit (duration-driven)')).toBe('Inherit (duration-driven)')
    expect(inheritLabel(45000)).toBe('Inherit (45000)')
    expect(inheritLabel(undefined)).toBe('Inherit (not set)')
  })

  it('names an inherited select value by its option label, never the wire value', () => {
    const options = [{ value: 'random_percentage', label: 'Random percentage of recorded think time' }, { value: 'per_action', label: 'Per action' }]
    expect(inheritLabel('random_percentage', options)).toBe('Inherit (Random percentage of recorded think time)')
    expect(inheritLabel('per_action', options)).toBe('Inherit (Per action)')
    // A value the select does not offer still shows, as stored.
    expect(inheritLabel('legacy', options)).toBe('Inherit (legacy)')
    expect(inheritLabel(undefined, options)).toBe('Inherit (not set)')
  })

  it('parses comma- and newline-separated lists', () => {
    expect(parseList('a, b ,c')).toEqual(['a', 'b', 'c'])
    expect(parseList('a\nb\n c ')).toEqual(['a', 'b', 'c'])
    expect(parseList('  ,  ')).toEqual([])
  })

  it('formats lists for display', () => {
    expect(formatList(['a', 'b'])).toBe('a, b')
    expect(formatList([])).toBe('')
    expect(formatList(undefined)).toBe('')
  })

  it('round-trips key=value maps', () => {
    const map = parseKeyValues('k=v\n x = y \nbad-line\n=novalue')
    expect(map).toEqual({ k: 'v', x: 'y' }) // 'bad-line' (no =) and '=novalue' (empty key) dropped
    expect(formatKeyValues({ k: 'v', x: 'y' })).toBe('k=v\nx=y')
    expect(formatKeyValues(undefined)).toBe('')
  })

  it('reads a whole-number field: empty is unset, fractions drop their decimals, and the value stays in range', () => {
    expect(parseIntegerInput('')).toBeUndefined()
    expect(parseIntegerInput('2.5')).toBe(2)
    expect(parseIntegerInput('-3')).toBe(0)
    expect(parseIntegerInput('2000000', 0, 1048576)).toBe(1048576)
    expect(parseIntegerInput('0.4', 1)).toBe(1)
  })
})
