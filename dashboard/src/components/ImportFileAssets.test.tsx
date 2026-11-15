// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ImportFileAssets from './ImportFileAssets'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'

function baseScript(dataSources: ScriptDefinition['data_sources'] = []): ScriptDefinition {
  return {
    name: 'File assets draft',
    version: '1',
    protocol: 'http',
    config: { base_url: 'https://example.test' },
    data_sources: dataSources,
    actions: [{ name: 'Upload', type: 'request', method: 'POST', target: '/upload', body: '{{file.upload_doc}}' }],
  }
}

describe('ImportFileAssets', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('treats the import placeholder as a missing asset', async () => {
    const script = baseScript([
      { name: 'upload_doc', type: 'file', strategy: 'sequential', first_row_header: false, inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]', encoding: 'text' },
      { name: 'spec_doc', type: 'file', strategy: 'sequential', first_row_header: false, inline_data: '[APEXLOAD_OPENAPI_FILE_PLACEHOLDER]', encoding: 'text' },
    ])
    await act(async () => {
      root.render(<ImportFileAssets script={script} upload={vi.fn()} onUploaded={vi.fn()} />)
    })

    expect(container.textContent).toContain('0/2 ready')
    expect(container.querySelector('input[aria-label="Upload asset for upload_doc"]')).not.toBeNull()
    expect(container.querySelector('input[aria-label="Upload asset for spec_doc"]')).not.toBeNull()
  })

  it('treats real inline content as ready', async () => {
    const script = baseScript([
      { name: 'embedded_bin', type: 'file', strategy: 'sequential', first_row_header: false, inline_data: 'AQID', encoding: 'base64' },
    ])
    await act(async () => {
      root.render(<ImportFileAssets script={script} upload={vi.fn()} onUploaded={vi.fn()} />)
    })

    expect(container.textContent).toContain('1/1 ready')
    expect(container.textContent).toContain('Ready')
    expect(container.querySelector('input[type="file"]')).toBeNull()
  })

  it('uploading replaces the placeholder with the stored reference', async () => {
    const script = baseScript([
      { name: 'upload_doc', type: 'file', strategy: 'sequential', first_row_header: false, inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]', encoding: 'text' },
    ])
    const stored = {
      name: 'upload_doc',
      type: 'file',
      strategy: 'sequential',
      first_row_header: false,
      storage_ref: 'file://assets/upload_doc',
    }
    const upload = vi.fn().mockResolvedValue(stored)
    const onUploaded = vi.fn()

    await act(async () => {
      root.render(<ImportFileAssets script={script} upload={upload} onUploaded={onUploaded} />)
    })

    const input = container.querySelector('input[aria-label="Upload asset for upload_doc"]') as HTMLInputElement
    const file = new File(['hello'], 'doc.pdf', { type: 'application/pdf' })
    Object.defineProperty(input, 'files', { value: [file], configurable: true })
    await act(async () => {
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(upload).toHaveBeenCalledWith(script.data_sources![0], file)
    expect(onUploaded).toHaveBeenCalledTimes(1)
    const updated = onUploaded.mock.calls[0][0] as ScriptDefinition
    const mergedSource = updated.data_sources![0]
    expect(mergedSource.storage_ref).toBe('file://assets/upload_doc')
    expect('inline_data' in mergedSource).toBe(false)
    expect('encoding' in mergedSource).toBe(false)
  })

  it('shows the upload error in the row', async () => {
    const script = baseScript([
      { name: 'upload_doc', type: 'file', strategy: 'sequential', first_row_header: false, inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]', encoding: 'text' },
    ])
    const upload = vi.fn().mockRejectedValue(new Error('File too large'))
    const onUploaded = vi.fn()

    await act(async () => {
      root.render(<ImportFileAssets script={script} upload={upload} onUploaded={onUploaded} />)
    })

    const input = container.querySelector('input[aria-label="Upload asset for upload_doc"]') as HTMLInputElement
    const file = new File(['hello'], 'doc.pdf', { type: 'application/pdf' })
    Object.defineProperty(input, 'files', { value: [file], configurable: true })
    await act(async () => {
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(onUploaded).not.toHaveBeenCalled()
    expect(container.textContent).toContain('File too large')
    expect(container.textContent).toContain('Missing asset')
  })

  it('renders nothing without file sources', async () => {
    const script = baseScript([
      { name: 'users', type: 'csv', strategy: 'sequential', first_row_header: false, inline_data: 'id\n1\n' },
    ])
    await act(async () => {
      root.render(<ImportFileAssets script={script} upload={vi.fn()} onUploaded={vi.fn()} />)
    })
    expect(container.innerHTML).toBe('')
  })

  it('disables sibling upload inputs while an asset upload is pending and preserves sequential bindings', async () => {
    const initial = baseScript([
      { name: 'doc_a', type: 'file', file_name: 'a.pdf', strategy: 'sequential', first_row_header: false, inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]', encoding: 'text' },
      { name: 'doc_b', type: 'file', file_name: 'b.pdf', strategy: 'sequential', first_row_header: false, inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]', encoding: 'text' },
    ])
    let resolveFirst!: (ds: ScriptDataSource) => void
    const upload = vi.fn()
      .mockImplementationOnce(() => new Promise<ScriptDataSource>(resolve => {
        resolveFirst = resolve
      }))
      .mockResolvedValueOnce({ name: 'doc_b', type: 'file', file_name: 'b.pdf', strategy: 'sequential', first_row_header: false, storage_ref: 'file://assets/doc_b' })

    let latestScript = initial
    const onUploaded = vi.fn((updated: ScriptDefinition) => {
      latestScript = updated
    })

    await act(async () => {
      root.render(<ImportFileAssets script={latestScript} upload={upload} onUploaded={onUploaded} />)
    })

    const inputA = container.querySelector('input[aria-label="Upload asset for doc_a"]') as HTMLInputElement
    const inputB = container.querySelector('input[aria-label="Upload asset for doc_b"]') as HTMLInputElement
    const fileA = new File(['a'], 'a.pdf', { type: 'application/pdf' })
    const fileB = new File(['b'], 'b.pdf', { type: 'application/pdf' })

    Object.defineProperty(inputA, 'files', { value: [fileA], configurable: true })
    await act(async () => {
      inputA.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(inputB.disabled).toBe(true)

    Object.defineProperty(inputB, 'files', { value: [fileB], configurable: true })
    await act(async () => {
      inputB.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(upload).toHaveBeenCalledTimes(1)

    await act(async () => {
      resolveFirst({ name: 'doc_a', type: 'file', file_name: 'a.pdf', strategy: 'sequential', first_row_header: false, storage_ref: 'file://assets/doc_a' })
    })
    await act(async () => {
      root.render(<ImportFileAssets script={latestScript} upload={upload} onUploaded={onUploaded} />)
    })

    const inputBAfter = container.querySelector('input[aria-label="Upload asset for doc_b"]') as HTMLInputElement
    expect(inputBAfter.disabled).toBe(false)
    Object.defineProperty(inputBAfter, 'files', { value: [fileB], configurable: true })
    await act(async () => {
      inputBAfter.dispatchEvent(new Event('change', { bubbles: true }))
    })

    expect(upload).toHaveBeenCalledTimes(2)
    expect(latestScript.data_sources?.[0].storage_ref).toBe('file://assets/doc_a')
    expect(latestScript.data_sources?.[1].storage_ref).toBe('file://assets/doc_b')
  })

  it('drops a stale upload when its data source is removed from script before upload settles', async () => {
    const initial = baseScript([
      { name: 'doc_a', type: 'file', file_name: 'a.pdf', strategy: 'sequential', first_row_header: false, inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]', encoding: 'text' },
    ])
    let resolveUpload!: (ds: ScriptDataSource) => void
    const upload = vi.fn(() => new Promise<ScriptDataSource>(resolve => {
      resolveUpload = resolve
    }))
    const onUploaded = vi.fn()

    await act(async () => {
      root.render(<ImportFileAssets script={initial} upload={upload} onUploaded={onUploaded} />)
    })

    const input = container.querySelector('input[aria-label="Upload asset for doc_a"]') as HTMLInputElement
    const file = new File(['a'], 'a.pdf', { type: 'application/pdf' })
    Object.defineProperty(input, 'files', { value: [file], configurable: true })
    await act(async () => {
      input.dispatchEvent(new Event('change', { bubbles: true }))
    })

    const replacement = baseScript([
      { name: 'doc_other', type: 'file', file_name: 'other.pdf', strategy: 'sequential', first_row_header: false, inline_data: '[APEXLOAD_IMPORT_FILE_PLACEHOLDER]', encoding: 'text' },
    ])
    await act(async () => {
      root.render(<ImportFileAssets script={replacement} upload={upload} onUploaded={onUploaded} />)
    })

    await act(async () => {
      resolveUpload({ name: 'doc_a', type: 'file', file_name: 'a.pdf', strategy: 'sequential', first_row_header: false, storage_ref: 'file://assets/doc_a' })
    })

    expect(onUploaded).not.toHaveBeenCalled()
  })
})
