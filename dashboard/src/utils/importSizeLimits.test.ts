import { describe, expect, it } from 'vitest'
import {
  formatImportLimitBytes,
  IMPORT_ARCHIVE_SUPPLEMENTAL_ENTRY_MAX_BYTES,
  IMPORT_MAX_FILE_BYTES,
  validateEnterpriseArchiveAttachmentSizes,
  validateHARPairSize,
  validateImportFileSize,
  validateImportFilesTotalSize,
  validateUtf8PayloadByteSize,
} from './importSizeLimits'

const MiB = 1024 * 1024

describe('importSizeLimits', () => {
  it('mirrors server upload limits from pkg/api/middleware.go', () => {
    expect(IMPORT_MAX_FILE_BYTES.har).toBe(300 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.enterprise_archive).toBe(100 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.bruno).toBe(64 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.jmeter).toBe(50 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.openapi).toBe(20 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.postman).toBe(20 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.wsdl).toBe(20 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.asyncapi).toBe(20 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.raml).toBe(20 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.devweb).toBe(20 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.cloudtest).toBe(20 * MiB)
    expect(IMPORT_MAX_FILE_BYTES['eventhubs-capture']).toBe(20 * MiB)
    expect(IMPORT_MAX_FILE_BYTES['broker-config']).toBe(20 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.k6).toBe(10 * MiB)
    expect(IMPORT_MAX_FILE_BYTES['recorder-export']).toBe(10 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.oracle).toBe(10 * MiB)
    expect(IMPORT_MAX_FILE_BYTES.sample).toBe(5 * MiB)
  })

  it('accepts files at the exact byte boundary and rejects 1 byte over', () => {
    expect(validateImportFileSize('har', { name: 'ok.har', size: 300 * MiB })).toEqual({ ok: true })
    const over = validateImportFileSize('har', { name: 'too-big.har', size: 300 * MiB + 1 })
    expect(over.ok).toBe(false)
    if (!over.ok) {
      expect(over.message).toContain('too-big.har is 300.0 MB; imports are limited to 300.0 MB.')
    }
  })

  it('checks individual and aggregate file sizes for batch drops', () => {
    expect(
      validateImportFilesTotalSize(
        'bruno',
        [
          { name: 'a.bru', size: 30 * MiB },
          { name: 'b.bru', size: 34 * MiB },
        ],
        'Bruno collection',
      ),
    ).toEqual({ ok: true })

    const overBatch = validateImportFilesTotalSize(
      'bruno',
      [
        { name: 'a.bru', size: 35 * MiB },
        { name: 'b.bru', size: 30 * MiB },
      ],
      'Bruno collection',
    )
    expect(overBatch.ok).toBe(false)
    if (!overBatch.ok) {
      expect(overBatch.message).toContain('Bruno collection total 65.0 MB; imports are limited to 64.0 MB.')
    }
  })

  it('formats B, KB, and MB cleanly', () => {
    expect(formatImportLimitBytes(512)).toBe('512 B')
    expect(formatImportLimitBytes(2048)).toBe('2.0 KB')
    expect(formatImportLimitBytes(20 * MiB)).toBe('20.0 MB')
  })

  it('enforces per-supplemental and combined archive upload byte limits', () => {
    expect(IMPORT_ARCHIVE_SUPPLEMENTAL_ENTRY_MAX_BYTES).toBe(64 * MiB)

    expect(
      validateEnterpriseArchiveAttachmentSizes({
        primaryFiles: [{ name: 'app.zip', size: 60 * MiB }],
        harFile: { name: 'replay.har', size: 20 * MiB },
        supplementalFiles: [{ name: 'deps.jar', size: 20 * MiB }],
      }),
    ).toEqual({ ok: true })

    const oversizeSupplemental = validateEnterpriseArchiveAttachmentSizes({
      primaryFiles: [{ name: 'app.zip', size: 1024 }],
      supplementalFiles: [{ name: 'huge.jar', size: 64 * MiB + 1 }],
    })
    expect(oversizeSupplemental.ok).toBe(false)
    if (!oversizeSupplemental.ok) {
      expect(oversizeSupplemental.message).toContain('64.0 MB')
    }

    const oversizeHar = validateEnterpriseArchiveAttachmentSizes({
      primaryFiles: [{ name: 'app.zip', size: 1024 }],
      harFile: { name: 'huge.har', size: 100 * MiB + 1 },
    })
    expect(oversizeHar.ok).toBe(false)
    if (!oversizeHar.ok) {
      expect(oversizeHar.message).toContain('100.0 MB')
    }

    const combinedOver = validateEnterpriseArchiveAttachmentSizes({
      primaryFiles: [{ name: 'app.zip', size: 60 * MiB }],
      harFile: { name: 'replay.har', size: 20 * MiB },
      supplementalFiles: [{ name: 'deps.jar', size: 25 * MiB }],
    })
    expect(combinedOver.ok).toBe(false)
    if (!combinedOver.ok) {
      expect(combinedOver.message).toContain('100.0 MB')
      expect(combinedOver.message).toContain('combined')
    }
  })

  it('validates serialized UTF-8 payload byte limits for sample and oracle JSON requests', () => {
    expect(validateUtf8PayloadByteSize('sample', 5 * MiB)).toEqual({ ok: true })
    const sampleOver = validateUtf8PayloadByteSize('sample', 5 * MiB + 1, 'Sample request payload')
    expect(sampleOver.ok).toBe(false)
    if (!sampleOver.ok) {
      expect(sampleOver.message).toContain('5.0 MB')
    }

    expect(validateUtf8PayloadByteSize('oracle', 10 * MiB)).toEqual({ ok: true })
    const oracleOver = validateUtf8PayloadByteSize('oracle', 10 * MiB + 1, 'Oracle review payload')
    expect(oracleOver.ok).toBe(false)
    if (!oracleOver.ok) {
      expect(oracleOver.message).toContain('10.0 MB')
    }
  })

  it('validates paired HAR captures against 300 MiB per capture (600 MiB paired)', () => {
    expect(
      validateHARPairSize(
        { name: 'run-a.har', size: 160 * MiB },
        { name: 'run-b.har', size: 160 * MiB },
      ),
    ).toEqual({ ok: true })
    expect(
      validateHARPairSize(
        { name: 'run-a.har', size: 300 * MiB },
        { name: 'run-b.har', size: 300 * MiB },
      ),
    ).toEqual({ ok: true })

    const oversizeCapture = validateHARPairSize(
      { name: 'run-a.har', size: 160 * MiB },
      { name: 'run-b.har', size: 300 * MiB + 1 },
    )
    expect(oversizeCapture.ok).toBe(false)
    if (!oversizeCapture.ok) {
      expect(oversizeCapture.message).toContain('300.0 MB')
    }
  })
})
