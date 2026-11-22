// Client-side pre-validation ceilings aligned byte-for-byte with pkg/api/middleware.go
// so oversized files fail immediately with clear guidance instead of freezing main-thread reads
// or failing after upload with HTTP 413.

const MiB = 1024 * 1024

export type ImportSizeKind =
  | 'enterprise_archive'
  | 'har'
  | 'bruno'
  | 'jmeter'
  | 'openapi'
  | 'postman'
  | 'wsdl'
  | 'asyncapi'
  | 'raml'
  | 'devweb'
  | 'cloudtest'
  | 'eventhubs-capture'
  | 'broker-config'
  | 'k6'
  | 'recorder-export'
  | 'oracle'
  | 'sample'

export const IMPORT_ARCHIVE_SUPPLEMENTAL_ENTRY_MAX_BYTES = 64 * MiB

export const IMPORT_MAX_FILE_BYTES: Record<ImportSizeKind, number> = {
  har: 300 * MiB,
  enterprise_archive: 100 * MiB,
  bruno: 64 * MiB,
  jmeter: 50 * MiB,
  openapi: 20 * MiB,
  postman: 20 * MiB,
  wsdl: 20 * MiB,
  asyncapi: 20 * MiB,
  raml: 20 * MiB,
  devweb: 20 * MiB,
  cloudtest: 20 * MiB,
  'eventhubs-capture': 20 * MiB,
  'broker-config': 20 * MiB,
  k6: 10 * MiB,
  'recorder-export': 10 * MiB,
  oracle: 10 * MiB,
  sample: 5 * MiB,
}

export type ImportFileSizeCheck =
  | { ok: true }
  | { ok: false; message: string }

export function formatImportLimitBytes(bytes: number): string {
  if (bytes >= MiB) return `${(bytes / MiB).toFixed(1)} MB`
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${bytes} B`
}

function guidanceForImportKind(kind: ImportSizeKind): string {
  switch (kind) {
    case 'har':
      return 'Filter static assets, export a smaller recording window, or save the capture without response bodies before retrying.'
    case 'enterprise_archive':
      return 'Remove replay result directories (result1/, logs, replay.har) or upload the uncompressed VuGen script folder directly.'
    case 'bruno':
      return 'Remove unrelated artifacts or split large requests across smaller collections.'
    case 'jmeter':
      return 'Trim large inline CSVs or extra artifacts inside the archive before retrying.'
    case 'sample':
      return 'Split large request/response samples or upload them via HAR / OpenAPI import instead.'
    case 'oracle':
      return 'Select only the core script and log excerpts needed for package review.'
    default:
      return 'Trim unused definitions or split large bundles before retrying.'
  }
}

export function validateImportFileSize(kind: ImportSizeKind, file: Pick<File, 'name' | 'size'>): ImportFileSizeCheck {
  const maxBytes = IMPORT_MAX_FILE_BYTES[kind]
  if (file.size <= maxBytes) return { ok: true }
  return {
    ok: false,
    message: `${file.name} is ${formatImportLimitBytes(file.size)}; imports are limited to ${formatImportLimitBytes(maxBytes)}. ${guidanceForImportKind(kind)}`,
  }
}

export function validateImportFilesTotalSize(
  kind: ImportSizeKind,
  files: ReadonlyArray<Pick<File, 'name' | 'size'>>,
  bundleLabel = 'Selected files',
): ImportFileSizeCheck {
  const maxBytes = IMPORT_MAX_FILE_BYTES[kind]
  if (files.length === 1) return validateImportFileSize(kind, files[0])
  for (const file of files) {
    const single = validateImportFileSize(kind, file)
    if (!single.ok) return single
  }
  const totalBytes = files.reduce((sum, file) => sum + (file.size || 0), 0)
  if (totalBytes <= maxBytes) return { ok: true }
  return {
    ok: false,
    message: `${bundleLabel} total ${formatImportLimitBytes(totalBytes)}; imports are limited to ${formatImportLimitBytes(maxBytes)}. ${guidanceForImportKind(kind)}`,
  }
}

export function validateEnterpriseArchiveAttachmentSizes({
  primaryFiles,
  harFile,
  supplementalFiles = [],
  bundleLabel = 'Archive source and attachments',
}: {
  primaryFiles: ReadonlyArray<Pick<File, 'name' | 'size'>>
  harFile?: Pick<File, 'name' | 'size'> | null
  supplementalFiles?: ReadonlyArray<Pick<File, 'name' | 'size'>>
  bundleLabel?: string
}): ImportFileSizeCheck {
  for (const file of supplementalFiles) {
    if (file.size > IMPORT_ARCHIVE_SUPPLEMENTAL_ENTRY_MAX_BYTES) {
      return {
        ok: false,
        message: `${file.name} is ${formatImportLimitBytes(file.size)}; supplemental archive files are limited to ${formatImportLimitBytes(IMPORT_ARCHIVE_SUPPLEMENTAL_ENTRY_MAX_BYTES)} each.`,
      }
    }
  }
  const archiveLimit = IMPORT_MAX_FILE_BYTES.enterprise_archive
  if (harFile && harFile.size > archiveLimit) {
    return {
      ok: false,
      message: `${harFile.name} is ${formatImportLimitBytes(harFile.size)}; archive-attached HAR files are limited to ${formatImportLimitBytes(archiveLimit)} combined with the archive. Remove large response bodies before attaching.`,
    }
  }
  const allFiles = [
    ...primaryFiles,
    ...(harFile ? [harFile] : []),
    ...supplementalFiles,
  ]
  const totalBytes = allFiles.reduce((sum, file) => sum + (file.size || 0), 0)
  if (totalBytes <= archiveLimit) return { ok: true }
  return {
    ok: false,
    message: `${bundleLabel} total ${formatImportLimitBytes(totalBytes)}; archive uploads are limited to ${formatImportLimitBytes(archiveLimit)} combined. ${guidanceForImportKind('enterprise_archive')}`,
  }
}

export function validateHARPairSize(
  primary: Pick<File, 'name' | 'size'>,
  comparison: Pick<File, 'name' | 'size'>,
): ImportFileSizeCheck {
  const primaryCheck = validateImportFileSize('har', primary)
  if (!primaryCheck.ok) return primaryCheck
  const comparisonCheck = validateImportFileSize('har', comparison)
  if (!comparisonCheck.ok) return comparisonCheck
  const maxPairedBytes = 2 * IMPORT_MAX_FILE_BYTES.har
  const totalBytes = (primary.size || 0) + (comparison.size || 0)
  if (totalBytes <= maxPairedBytes) return { ok: true }
  return {
    ok: false,
    message: `HAR captures total ${formatImportLimitBytes(totalBytes)}; paired HAR imports are limited to ${formatImportLimitBytes(maxPairedBytes)} combined (${formatImportLimitBytes(IMPORT_MAX_FILE_BYTES.har)} per capture). ${guidanceForImportKind('har')}`,
  }
}

export function validateUtf8PayloadByteSize(
  kind: ImportSizeKind,
  utf8Bytes: number,
  label = 'Import request payload',
): ImportFileSizeCheck {
  const maxBytes = IMPORT_MAX_FILE_BYTES[kind]
  if (utf8Bytes <= maxBytes) return { ok: true }
  return {
    ok: false,
    message: `${label} is ${formatImportLimitBytes(utf8Bytes)}; imports are limited to ${formatImportLimitBytes(maxBytes)}. ${guidanceForImportKind(kind)}`,
  }
}
