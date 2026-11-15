import { describe, expect, it } from 'vitest'

import {
  formatBytesWithHint,
  formatRuntimeUnitValue,
  formatMillisecondsAsSecondsDuration,
  formatMillisecondsAsSecondsValue,
  formatMillisecondsRangeAsSecondsDuration,
  formatMillisecondsReadable,
  formatMillisecondsWithHint,
  formatPacingTiming,
  formatThinkTimeMean,
  parseMillisecondsInput,
  parseSecondsInputAsMilliseconds,
} from './runtimeTiming'

describe('runtimeTiming', () => {
  it('formats millisecond values as decimal seconds without losing millisecond precision', () => {
    expect(formatMillisecondsAsSecondsValue(5000)).toBe('5')
    expect(formatMillisecondsAsSecondsValue(2500)).toBe('2.5')
    expect(formatMillisecondsAsSecondsValue(1)).toBe('0.001')
    expect(formatMillisecondsAsSecondsValue(undefined, 0, true)).toBe('')
    expect(formatMillisecondsAsSecondsDuration(1000)).toBe('1 second')
    expect(formatMillisecondsAsSecondsDuration(5000)).toBe('5 seconds')
    expect(formatMillisecondsRangeAsSecondsDuration(2500, 7500)).toBe('2.5–7.5 seconds')
  })

  it('converts decimal second input back to integer milliseconds', () => {
    expect(parseSecondsInputAsMilliseconds('5')).toBe(5000)
    expect(parseSecondsInputAsMilliseconds('2.5')).toBe(2500)
    expect(parseSecondsInputAsMilliseconds('0.001')).toBe(1)
    expect(parseSecondsInputAsMilliseconds('0.0005')).toBe(1)
    expect(parseSecondsInputAsMilliseconds('')).toBeUndefined()
    expect(parseSecondsInputAsMilliseconds('not-a-number')).toBeNull()
    expect(parseSecondsInputAsMilliseconds('-2')).toBe(0)
    expect(parseSecondsInputAsMilliseconds('1e308')).toBeNull()
    expect(parseSecondsInputAsMilliseconds(String(Number.MAX_SAFE_INTEGER))).toBeNull()
  })

  it('formats every pacing timing mode in milliseconds with a seconds hint while leaving TPS unchanged', () => {
    expect(formatPacingTiming({ type: 'none' })).toBe('None')
    expect(formatPacingTiming({ type: 'fixed_delay', delay_ms: 250 })).toBe('Fixed delay · 250 ms')
    expect(formatPacingTiming({ type: 'fixed_interval', interval_ms: 5000 })).toBe('Fixed interval · 5000 ms (5 s)')
    expect(formatPacingTiming({ type: 'random_delay', min_delay_ms: 100, max_delay_ms: 300 })).toBe('Random delay · 100–300 ms')
    expect(formatPacingTiming({ type: 'random_interval', min_interval_ms: 2500, max_interval_ms: 7500 })).toBe('Random interval · 2500–7500 ms (2.5–7.5 s)')
    expect(formatPacingTiming({ type: 'tps', tps: 50 })).toBe('Target TPS · 50')
  })

  it('writes a millisecond value with its readable seconds hint', () => {
    expect(formatMillisecondsWithHint(45000)).toBe('45000 ms (45 s)')
    expect(formatMillisecondsWithHint(500)).toBe('500 ms')
    expect(formatMillisecondsWithHint(undefined)).toBe('0 ms')
    expect(formatMillisecondsReadable(1500)).toBe('1.5 s')
    expect(formatMillisecondsReadable(0)).toBe('')
    expect(formatThinkTimeMean('gaussian', 3000)).toBe('Gaussian · 3000 ms (3 s)')
    expect(formatThinkTimeMean(undefined, 250)).toBe('Fixed · 250 ms')
  })

  it('reads typed milliseconds as a whole number, keeping an invalid draft local', () => {
    expect(parseMillisecondsInput('45000')).toBe(45000)
    expect(parseMillisecondsInput('2.6')).toBe(3)
    expect(parseMillisecondsInput('-5')).toBe(0)
    expect(parseMillisecondsInput('')).toBeUndefined()
    expect(parseMillisecondsInput('abc')).toBeNull()
    expect(parseMillisecondsInput('1e308')).toBeNull()
  })

  it('writes a byte or millisecond value in its catalog unit with a readable hint', () => {
    expect(formatBytesWithHint(1048576)).toBe('1048576 bytes (1 MiB)')
    expect(formatBytesWithHint(102400)).toBe('102400 bytes (100 KiB)')
    expect(formatBytesWithHint(512)).toBe('512 bytes')
    expect(formatRuntimeUnitValue(45000, 'ms')).toBe('45000 ms (45 s)')
    expect(formatRuntimeUnitValue(1536, 'bytes')).toBe('1536 bytes (1.5 KiB)')
    expect(formatRuntimeUnitValue(3, undefined)).toBe('3')
  })
})
