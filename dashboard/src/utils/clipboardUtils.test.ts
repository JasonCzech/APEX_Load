// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'

import { copyFetchedTextToClipboard } from './clipboardUtils'

describe('copyFetchedTextToClipboard', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('starts the write before the text is read, while the browser still allows it', async () => {
    const write = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('ClipboardItem', class { constructor(readonly data: Record<string, Promise<Blob>>) {} })
    vi.stubGlobal('navigator', { clipboard: { write } })
    let answer: (text: string) => void = () => undefined
    const copied = copyFetchedTextToClipboard(new Promise(resolve => { answer = resolve }))
    expect(write).toHaveBeenCalledTimes(1)
    answer('ticket')
    expect(await copied).toBe(true)
    expect((await write.mock.calls[0][0][0].data['text/plain']).size).toBe(6)
  })

  it('writes the text once it is read where items take no promise, and rejects as the read does', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    vi.stubGlobal('navigator', { clipboard: { writeText } })
    expect(await copyFetchedTextToClipboard(Promise.resolve('ticket'))).toBe(true)
    expect(writeText).toHaveBeenCalledWith('ticket')
    await expect(copyFetchedTextToClipboard(Promise.reject(new Error('gone')))).rejects.toThrow('gone')
  })
})
