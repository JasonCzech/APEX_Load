import { importFileLogicalPath, importLogicalBase } from './importLogicalPath'
import { importJunkReason } from './utils/importJunkFiles'

function safeFileLogicalPath(file: File): string {
  try {
    return importFileLogicalPath(file)
  } catch {
    return (file.webkitRelativePath || file.name || '').replace(/\\/g, '/')
  }
}

export function fileHasRelativeFolderPath(file: File): boolean {
  return safeFileLogicalPath(file).includes('/')
}

export type NativeImportTarget = {
  launcher: string
  mode?: string | null
}

export type NativeImportRequest = NativeImportTarget & {
  id: number
  files: File[]
}

const ZIP_END_OF_DIRECTORY_BYTES = 22
const ZIP_MAX_COMMENT_BYTES = 0xffff
const ZIP_CENTRAL_DIRECTORY_HEADER_BYTES = 46
const ZIP_LOCAL_HEADER_BYTES = 30
const ZIP_CENTRAL_DIRECTORY_READ_BYTES = 256 * 1024
const ZIP_END_OF_DIRECTORY_SIGNATURE = 0x06054b50
const ZIP_CENTRAL_DIRECTORY_SIGNATURE = 0x02014b50
const ZIP_LOCAL_HEADER_SIGNATURE = 0x04034b50
const USR_METADATA_MAX_BYTES = 64 * 1024

type ZipDirectoryEntryMeta = {
  compressionMethod: number
  compressedSize: number
  uncompressedSize: number
  localHeaderOffset: number
}

function isZipArchiveFile(file: File): boolean {
  return file.name.toLowerCase().endsWith('.zip')
}

// visitZipMemberNames walks the member names of a ZIP's central directory with
// bounded reads, calling visit for each until it returns true. It resolves true
// when every member was visited or the visitor stopped the walk, and false when
// the archive cannot be read.
async function visitZipMemberNames(
  file: File,
  visit: (memberName: string, entry: ZipDirectoryEntryMeta) => boolean,
): Promise<boolean> {
  if (file.size === 0) return false
  try {
    // The end record gives the exact central-directory range. Reading from that
    // offset avoids false negatives when a large directory pushes an early
    // OpenCollection entry outside a fixed tail window, while every browser
    // allocation remains bounded to a header or member name.
    const tailStart = Math.max(0, file.size - ZIP_END_OF_DIRECTORY_BYTES - ZIP_MAX_COMMENT_BYTES)
    const tail = new Uint8Array(await file.slice(tailStart).arrayBuffer())
    let centralDirectoryOffset = -1
    let centralDirectorySize = -1
    let totalEntries = -1
    for (let offset = tail.length - ZIP_END_OF_DIRECTORY_BYTES; offset >= 0; offset -= 1) {
      const view = new DataView(tail.buffer, tail.byteOffset + offset, ZIP_END_OF_DIRECTORY_BYTES)
      if (view.getUint32(0, true) !== ZIP_END_OF_DIRECTORY_SIGNATURE) continue
      const diskNumber = view.getUint16(4, true)
      const centralDirectoryDisk = view.getUint16(6, true)
      const entriesOnDisk = view.getUint16(8, true)
      const entries = view.getUint16(10, true)
      const directorySize = view.getUint32(12, true)
      const directoryOffset = view.getUint32(16, true)
      const commentLength = view.getUint16(20, true)
      const absoluteEndOffset = tailStart + offset
      if (absoluteEndOffset + ZIP_END_OF_DIRECTORY_BYTES + commentLength !== file.size ||
        diskNumber !== 0 || centralDirectoryDisk !== 0 || entriesOnDisk !== entries ||
        entries === 0xffff || directorySize === 0xffffffff || directoryOffset === 0xffffffff ||
        directoryOffset + directorySize > absoluteEndOffset) continue
      centralDirectoryOffset = directoryOffset
      centralDirectorySize = directorySize
      totalEntries = entries
      break
    }
    if (centralDirectoryOffset < 0 || centralDirectorySize < 0 || totalEntries < 0) return false

    const decoder = new TextDecoder('utf-8')
    const directoryEnd = centralDirectoryOffset + centralDirectorySize
    let chunkStart = -1
    let chunk = new Uint8Array()
    const readDirectoryRange = async (offset: number, length: number) => {
      if (offset < centralDirectoryOffset || offset + length > directoryEnd) return null
      if (offset < chunkStart || offset + length > chunkStart + chunk.length) {
        chunkStart = offset
        chunk = new Uint8Array(await file.slice(
          offset,
          Math.min(directoryEnd, offset + Math.max(length, ZIP_CENTRAL_DIRECTORY_READ_BYTES)),
        ).arrayBuffer())
      }
      const relativeOffset = offset - chunkStart
      return chunk.subarray(relativeOffset, relativeOffset + length)
    }
    let entryOffset = centralDirectoryOffset
    for (let entryIndex = 0; entryIndex < totalEntries; entryIndex += 1) {
      if (entryOffset + ZIP_CENTRAL_DIRECTORY_HEADER_BYTES > directoryEnd) return false
      const header = await readDirectoryRange(entryOffset, ZIP_CENTRAL_DIRECTORY_HEADER_BYTES)
      if (!header) return false
      const view = new DataView(header.buffer, header.byteOffset, header.byteLength)
      if (view.getUint32(0, true) !== ZIP_CENTRAL_DIRECTORY_SIGNATURE) return false
      const compressionMethod = view.getUint16(10, true)
      const compressedSize = view.getUint32(20, true)
      const uncompressedSize = view.getUint32(24, true)
      const nameLength = view.getUint16(28, true)
      const extraLength = view.getUint16(30, true)
      const commentLength = view.getUint16(32, true)
      const localHeaderOffset = view.getUint32(42, true)
      const nameStart = entryOffset + ZIP_CENTRAL_DIRECTORY_HEADER_BYTES
      const nameEnd = nameStart + nameLength
      const nextEntryOffset = nameEnd + extraLength + commentLength
      if (nextEntryOffset > directoryEnd) return false
      const name = await readDirectoryRange(nameStart, nameLength)
      if (!name) return false
      if (visit(decoder.decode(name).replace(/\\/g, '/'), {
        compressionMethod,
        compressedSize,
        uncompressedSize,
        localHeaderOffset,
      })) return true
      entryOffset = nextEntryOffset
    }
    return true
  } catch {
    return false
  }
}

function zipMemberBase(memberName: string): string {
  return (memberName.split('/').pop() || '').toLowerCase()
}

export async function archiveContainsOpenCollectionMarker(file: File): Promise<boolean> {
  if (!isZipArchiveFile(file)) return false
  let found = false
  await visitZipMemberNames(file, memberName => {
    if (zipMemberIsOSMetadata(memberName)) return false
    found = /^opencollection\.ya?ml$/.test(zipMemberBase(memberName))
    return found
  })
  return found
}

function isVuGenBoilerplateStubName(base: string): boolean {
  return /^(?:vuser_init|action|vuser_end|pre_cci)\.c$/.test(base) || base === 'globals.h'
}

async function usrEntryDeclaresJMeter(file: File, entry: ZipDirectoryEntryMeta | null): Promise<boolean> {
  if (
    !entry
    || entry.compressedSize === 0xffffffff
    || entry.uncompressedSize === 0xffffffff
    || entry.localHeaderOffset === 0xffffffff
    || entry.compressedSize === 0
    || entry.uncompressedSize === 0
    || entry.compressedSize > USR_METADATA_MAX_BYTES
    || entry.uncompressedSize > USR_METADATA_MAX_BYTES
    || (entry.compressionMethod !== 0 && entry.compressionMethod !== 8)
  ) {
    return false
  }
  try {
    if (entry.localHeaderOffset + ZIP_LOCAL_HEADER_BYTES > file.size) return false
    const localHeader = new Uint8Array(
      await file.slice(entry.localHeaderOffset, entry.localHeaderOffset + ZIP_LOCAL_HEADER_BYTES).arrayBuffer(),
    )
    if (localHeader.byteLength < ZIP_LOCAL_HEADER_BYTES) return false
    const localView = new DataView(localHeader.buffer, localHeader.byteOffset, localHeader.byteLength)
    if (localView.getUint32(0, true) !== ZIP_LOCAL_HEADER_SIGNATURE) return false
    const localNameLength = localView.getUint16(26, true)
    const localExtraLength = localView.getUint16(28, true)
    const dataStart = entry.localHeaderOffset + ZIP_LOCAL_HEADER_BYTES + localNameLength + localExtraLength
    if (dataStart + entry.compressedSize > file.size) return false
    const payload = new Uint8Array(await file.slice(dataStart, dataStart + entry.compressedSize).arrayBuffer())
    let rawBytes: Uint8Array
    if (entry.compressionMethod === 0) {
      rawBytes = payload.subarray(0, Math.min(payload.byteLength, entry.uncompressedSize))
    } else {
      if (typeof DecompressionStream !== 'function') return false
      const reader = new Blob([payload]).stream().pipeThrough(new DecompressionStream('deflate-raw')).getReader()
      const chunks: Uint8Array[] = []
      let total = 0
      try {
        while (true) {
          const { done, value } = await reader.read()
          if (done) break
          if (!value || value.byteLength === 0) continue
          total += value.byteLength
          if (total > USR_METADATA_MAX_BYTES) {
            await reader.cancel().catch(() => undefined)
            return false
          }
          chunks.push(value)
        }
      } finally {
        reader.releaseLock()
      }
      rawBytes = new Uint8Array(total)
      let offset = 0
      for (const chunk of chunks) {
        rawBytes.set(chunk, offset)
        offset += chunk.byteLength
      }
    }
    const text = new TextDecoder('utf-8').decode(rawBytes)
    return /^\s*(?:Type|ActiveTypes)\s*=\s*JMeter\b/im.test(text)
  } catch {
    return false
  }
}

// archiveIsJMeterProject recognizes a ZIP or LoadRunner Enterprise USZ whose
// only scripts are JMeter plans: a .jmx with no non-stub VuGen C/Java source
// (and no TruClient JS/TS paired with a .usr project). When boilerplate VuGen
// C stubs (vuser_init.c, Action.c, vuser_end.c, pre_cci.c, globals.h) sit
// beside a .jmx, the single .usr manifest must declare Type=JMeter so real
// VuGen C archives that also bundle a .jmx stay on Enterprise Archive import.
export async function archiveIsJMeterProject(file: File): Promise<boolean> {
  const name = file.name.toLowerCase()
  if (!name.endsWith('.zip') && !name.endsWith('.usz')) return false
  let plans = false
  let hasUsr = false
  let usrCount = 0
  let usrEntry: ZipDirectoryEntryMeta | null = null
  let hasStubCLikeSource = false
  let hasNonStubCLikeSource = false
  let hasScript = false
  const complete = await visitZipMemberNames(file, (memberName, entry) => {
    if (zipMemberIsOSMetadata(memberName)) return false
    const base = zipMemberBase(memberName)
    if (base.endsWith('.jmx')) plans = true
    if (base.endsWith('.usr')) {
      hasUsr = true
      usrCount += 1
      usrEntry = usrCount === 1 ? entry : null
    }
    if (/\.(?:c|h|java)$/.test(base)) {
      if (isVuGenBoilerplateStubName(base)) hasStubCLikeSource = true
      else hasNonStubCLikeSource = true
    }
    if (/\.(?:js|ts)$/.test(base)) hasScript = true
    return hasNonStubCLikeSource || (hasUsr && hasScript)
  })
  if (!complete || !plans || hasNonStubCLikeSource || (hasUsr && hasScript)) return false
  if (!hasStubCLikeSource) return true
  return usrCount === 1 && await usrEntryDeclaresJMeter(file, usrEntry)
}

// A zipped HAR capture, as the HAR capture guide asks for sensitive captures:
// the HAR importer unwraps the one .har inside (pkg/api/har_import_archive.go).
export function isHARCaptureFileName(fileName: string): boolean {
  const name = fileName.toLowerCase()
  return name.endsWith('.har') || name.endsWith('.har.zip')
}

function zipMemberIsOSMetadata(memberName: string): boolean {
  const normalized = memberName.replace(/\\/g, '/')
  return normalized.endsWith('/') || !zipMemberBase(normalized) || Boolean(importJunkReason(normalized))
}

interface ZipImportSignature {
  complete: boolean
  fileCount: number
  hasUsr: boolean
  hasVuGenScript: boolean
  hasScript: boolean
  hasOpenCollection: boolean
  hasBrunoJson: boolean
  hasBru: boolean
  hasRaml: boolean
  hasWsdl: boolean
  hasCloudTestXml: boolean
  hasJmx: boolean
  harCount: number
  hasStructuredSpec: boolean
  firstLogEntry: string | null
  allLogOnly: boolean
}

async function inspectZipImportMembers(file: File): Promise<ZipImportSignature> {
  const signature: ZipImportSignature = {
    complete: false,
    fileCount: 0,
    hasUsr: false,
    hasVuGenScript: false,
    hasScript: false,
    hasOpenCollection: false,
    hasBrunoJson: false,
    hasBru: false,
    hasRaml: false,
    hasWsdl: false,
    hasCloudTestXml: false,
    hasJmx: false,
    harCount: 0,
    hasStructuredSpec: false,
    firstLogEntry: null,
    allLogOnly: true,
  }
  const lowerName = file.name.toLowerCase()
  if (!lowerName.endsWith('.zip') && !lowerName.endsWith('.usz')) return signature
  let hasNonStubVuGenScript = false
  let hasStubVuGenScript = false
  let usrCount = 0
  let usrEntry: ZipDirectoryEntryMeta | null = null
  signature.complete = await visitZipMemberNames(file, (memberName, entry) => {
    if (zipMemberIsOSMetadata(memberName)) return false
    const base = zipMemberBase(memberName)
    signature.fileCount += 1
    if (base.endsWith('.usr')) {
      signature.hasUsr = true
      usrCount += 1
      usrEntry = usrCount === 1 ? entry : null
    }
    if (/\.(?:c|h|java)$/.test(base)) {
      if (isVuGenBoilerplateStubName(base)) hasStubVuGenScript = true
      else hasNonStubVuGenScript = true
    }
    if (/\.(?:js|ts)$/.test(base)) signature.hasScript = true
    if (/^opencollection\.ya?ml$/.test(base)) signature.hasOpenCollection = true
    if (base === 'bruno.json') signature.hasBrunoJson = true
    if (base.endsWith('.bru')) signature.hasBru = true
    if (base.endsWith('.raml')) signature.hasRaml = true
    if (base.endsWith('.wsdl')) signature.hasWsdl = true
    if (/^(?:cloudtest.*|.*(?:clip|composition).*)\.xml$/.test(base)) signature.hasCloudTestXml = true
    if (base.endsWith('.jmx')) signature.hasJmx = true
    if (base.endsWith('.har')) signature.harCount += 1
    if (/\.(?:json|yaml|yml|xml)$/.test(base)) signature.hasStructuredSpec = true
    if (base.endsWith('.txt') || base.endsWith('.log')) {
      if (!signature.firstLogEntry) signature.firstLogEntry = memberName
    } else {
      signature.allLogOnly = false
    }
    return false
  })
  const usrIsJMeter = signature.hasJmx && !hasNonStubVuGenScript && hasStubVuGenScript && usrCount === 1
    && await usrEntryDeclaresJMeter(file, usrEntry)
  signature.hasVuGenScript = hasNonStubVuGenScript || (hasStubVuGenScript && !usrIsJMeter)
  if (!signature.complete || signature.fileCount === 0) {
    signature.allLogOnly = false
  }
  return signature
}

// archiveIsZippedHARCapture recognizes a ZIP holding one or two .har captures and
// nothing else but folders and OS metadata, matching pkg/api/har_import_archive.go.
// An archive with anything more (a VuGen script keeping a HAR beside its sources)
// stays with the enterprise archive importer.
export async function archiveIsZippedHARCapture(file: File): Promise<boolean> {
  if (!isZipArchiveFile(file)) return false
  let captures = 0
  let other = false
  const complete = await visitZipMemberNames(file, memberName => {
    if (zipMemberIsOSMetadata(memberName)) return false
    if (zipMemberBase(memberName).endsWith('.har')) captures += 1
    else other = true
    return other || captures > 2
  })
  return complete && !other && captures >= 1 && captures <= 2
}

export async function archiveContainsRAMLRoot(file: File): Promise<boolean> {
  if (!isZipArchiveFile(file)) return false
  const sig = await inspectZipImportMembers(file)
  return sig.complete && !sig.hasUsr && !sig.hasVuGenScript && !sig.hasJmx && sig.hasRaml
}

export async function archiveContainsWSDL(file: File): Promise<boolean> {
  if (!isZipArchiveFile(file)) return false
  const sig = await inspectZipImportMembers(file)
  return sig.complete && !sig.hasUsr && !sig.hasVuGenScript && !sig.hasJmx && sig.hasWsdl
}

export async function archiveIsCloudTestXML(file: File): Promise<boolean> {
  if (!isZipArchiveFile(file)) return false
  const sig = await inspectZipImportMembers(file)
  return sig.complete && !sig.hasUsr && !sig.hasVuGenScript && !sig.hasJmx && !sig.hasWsdl && sig.hasCloudTestXml
}

export async function archiveContainsBrunoCollection(file: File): Promise<boolean> {
  if (!isZipArchiveFile(file)) return false
  const sig = await inspectZipImportMembers(file)
  return sig.complete && !sig.hasUsr && !sig.hasVuGenScript && (sig.hasOpenCollection || (sig.hasBrunoJson && sig.hasBru))
}

export async function archiveIsReplayLogOnly(file: File): Promise<string | null> {
  const sig = await inspectZipImportMembers(file)
  if (!sig.complete || sig.fileCount === 0 || !sig.allLogOnly) return null
  if (sig.hasUsr || sig.hasVuGenScript || sig.hasScript || sig.hasJmx || sig.hasRaml || sig.hasWsdl || sig.hasBru || sig.harCount > 0 || sig.hasStructuredSpec) {
    return null
  }
  return sig.firstLogEntry
}

// Whether a dropped file is a HAR capture, plain or zipped.
export async function fileIsHARCapture(file: File): Promise<boolean> {
  if (isHARCaptureFileName(file.name)) return true
  try {
    return await archiveIsZippedHARCapture(file)
  } catch {
    return false
  }
}

export function nativeImportTargetForFileName(fileName: string): NativeImportTarget {
  const name = fileName.toLowerCase()
  if (name.endsWith('.bruno.zip') || name.endsWith('.bruno.tar') || name.endsWith('.bruno.tar.gz') || name.endsWith('.bru')) return { launcher: 'bruno' }
  if (isHARCaptureFileName(name)) return { launcher: 'traffic_har', mode: 'auto_detect' }
  if (name.endsWith('.zip') || name.endsWith('.usz')) return { launcher: 'enterprise_archive' }
  if (name.endsWith('.jmx')) return { launcher: 'jmeter' }
  if (name.endsWith('.postman_collection.json') || name.endsWith('.postman_environment.json')) return { launcher: 'postman' }
  if (name.endsWith('.asyncapi.json') || name.endsWith('.asyncapi.yaml') || name.endsWith('.asyncapi.yml')) return { launcher: 'asyncapi' }
  if (name.endsWith('.openapi.json') || name.endsWith('.openapi.yaml') || name.endsWith('.openapi.yml')) return { launcher: 'openapi' }
  if (name.endsWith('.wsdl') || name.endsWith('.xml')) return { launcher: 'wsdl' }
  if (name.endsWith('.raml')) return { launcher: 'raml' }
  if (name.endsWith('.yaml') || name.endsWith('.yml')) return { launcher: 'yaml_chooser' }
  if (name.endsWith('.avro')) return { launcher: 'eventhubs_capture' }
  if (name.endsWith('.mqsc') || name.endsWith('.properties')) return { launcher: 'broker_config' }
  if (name.endsWith('.js') || name.endsWith('.ts')) return { launcher: 'k6' }
  if (name.endsWith('.http') || name.endsWith('.curl') || name.endsWith('.sh') || name.endsWith('.txt')) return { launcher: 'sample', mode: 'standard_api' }
  return { launcher: 'openapi' }
}

// The extensions some script importer reads. nativeImportTargetForFileName
// routes any other name to the OpenAPI importer as a last resort, so a drop
// checks this first instead of opening an importer that will refuse the file.
const SUPPORTED_IMPORT_EXTENSIONS = [
  '.bru', '.bruno.zip', '.bruno.tar', '.bruno.tar.gz', '.zip', '.usz', '.jmx', '.har',
  '.json', '.wsdl', '.xml', '.raml', '.yaml', '.yml', '.avro', '.mqsc', '.properties',
  '.js', '.ts', '.http', '.curl', '.sh', '.txt',
]

export function isSupportedNativeImportFileName(fileName: string): boolean {
  const name = fileName.toLowerCase()
  return SUPPORTED_IMPORT_EXTENSIONS.some(extension => name.endsWith(extension))
}

export function hasBrunoSourceMarkers(content: string): boolean {
  const aliases = ['http', 'graphql', 'graphql-request', 'grpc', 'grpc-request', 'ws', 'ws-request', 'websocket', 'websocket-request', 'app', 'bruno-app']
  if (/^\s*opencollection\s*:/im.test(content)) return true
  if (/^\s*info\s*:/im.test(content) &&
      /^\s*type\s*:\s*(http|graphql(?:-request)?|grpc(?:-request)?|ws(?:-request)?|websocket(?:-request)?|app|bruno-app)\s*$/im.test(content)) {
    return true
  }
  try {
    const parsed = JSON.parse(content) as { info?: { type?: unknown }; opencollection?: unknown }
    const itemType = typeof parsed.info?.type === 'string' ? parsed.info.type.toLowerCase() : ''
    return parsed.opencollection !== undefined || aliases.includes(itemType)
  } catch {
    return false
  }
}

export function isOpenCollectionFileName(file: File): boolean {
  try {
    return /^opencollection\.ya?ml$/i.test(importLogicalBase(importFileLogicalPath(file)))
  } catch {
    return false
  }
}

export async function filesContainNativeBrunoSource(files: File[]): Promise<boolean> {
  const usable = files.filter(Boolean)
  if (usable.some(isOpenCollectionFileName)) return true
  const matches = await Promise.all(usable.map(async file => {
    const name = file.name.toLowerCase()
    if (name.endsWith('.zip')) return archiveContainsOpenCollectionMarker(file)
    if (!name.endsWith('.yaml') && !name.endsWith('.yml') && !name.endsWith('.json')) return false
    try {
      return hasBrunoSourceMarkers(await file.slice(0, 128 * 1024).text())
    } catch {
      return false
    }
  }))
  return matches.some(Boolean)
}

function hasOpenAPISourceMarkers(content: string): boolean {
  if (/^\s*(openapi|swagger)\s*:/im.test(content) || /^\s*paths\s*:/im.test(content)) return true
  try {
    const parsed = JSON.parse(content) as { openapi?: unknown; swagger?: unknown; paths?: unknown }
    return parsed.openapi !== undefined || parsed.swagger !== undefined || parsed.paths !== undefined
  } catch {
    return false
  }
}

// Chrome DevTools Recorder exports are a `steps` array whose entries carry a
// recorder step `type` and ranked `selectors` candidates. Matched with regexes
// so a recording larger than the 128 KiB sniff window still classifies.
function hasRecorderSourceMarkers(content: string): boolean {
  if (!/"steps"\s*:\s*\[/.test(content)) return false
  if (/"selectors"\s*:\s*\[/.test(content)) return true
  return /"type"\s*:\s*"(?:setViewport|emulateNetworkConditions|navigate|click|doubleClick|hover|change|keyDown|keyUp|waitForElement|waitForExpression|scroll|close|customStep)"/.test(content)
}

function scriptImportTargetFromContent(content: string): NativeImportTarget | null {
  if (/\bload\.(?:WebRequest|initialize|action|sleep|Transaction)\b/.test(content)) {
    return { launcher: 'devweb' }
  }
  if (/from\s+['"]@playwright\/test['"]|require\(['"]@playwright\/test['"]\)|\bpage\.(?:goto|click|fill|locator)\s*\(/.test(content)) {
    return { launcher: 'recorder_export' }
  }
  if (/from\s+['"]k6(?:\/http)?['"]|require\(['"]k6(?:\/http)?['"]\)|\bhttp\.(?:get|post|put|patch|del|request)\s*\(/.test(content)) {
    return { launcher: 'k6' }
  }
  return null
}

export async function nativeImportTargetForFile(file: File): Promise<NativeImportTarget> {
  const name = file.name.toLowerCase()
  if (isOpenCollectionFileName(file)) return { launcher: 'bruno', mode: 'native_requests' }
  if (isZipArchiveFile(file) && !name.endsWith('.bruno.zip')) {
    const sig = await inspectZipImportMembers(file)
    if (sig.complete) {
      const isVuGenProject = sig.hasVuGenScript || (sig.hasUsr && sig.hasScript)
      if (!sig.hasUsr && !isVuGenProject && sig.hasOpenCollection) return { launcher: 'bruno', mode: 'native_requests' }
      if (!sig.hasUsr && !isVuGenProject && sig.hasBrunoJson && sig.hasBru) return { launcher: 'bruno' }
      if (sig.hasJmx && !isVuGenProject) return { launcher: 'jmeter' }
      if (sig.harCount >= 1 && sig.harCount <= 2 && sig.fileCount === sig.harCount) {
        return { launcher: 'traffic_har', mode: 'auto_detect' }
      }
      if (!sig.hasUsr && !isVuGenProject && !sig.hasJmx && sig.hasRaml) return { launcher: 'raml' }
      if (!sig.hasUsr && !isVuGenProject && !sig.hasJmx && sig.hasWsdl) return { launcher: 'wsdl' }
      if (!sig.hasUsr && !isVuGenProject && !sig.hasJmx && !sig.hasWsdl && sig.hasCloudTestXml) return { launcher: 'cloudtest' }
    }
  } else if (await archiveIsJMeterProject(file)) {
    return { launcher: 'jmeter' }
  }
  const namedTarget = nativeImportTargetForFileName(name)
  if (name.endsWith('.xml') && typeof file.slice === 'function') {
    const content = await file.slice(0, 128 * 1024).text()
    if (/<jmeterTestPlan\b/i.test(content)) return { launcher: 'jmeter' }
    if (/<(?:testClip|composition)\b|soasta\.com/i.test(content)) return { launcher: 'cloudtest' }
    return namedTarget
  }
  if (name.endsWith('.js') || name.endsWith('.ts')) {
    const content = await file.slice(0, 128 * 1024).text()
    return scriptImportTargetFromContent(content) || namedTarget
  }
  const inspectContent = (name.endsWith('.yaml') || name.endsWith('.yml') || name.endsWith('.json')) &&
    !name.endsWith('.postman_collection.json') &&
    !name.endsWith('.postman_environment.json') &&
    !name.endsWith('.asyncapi.json') &&
    !name.endsWith('.openapi.json')
  if (!inspectContent) return namedTarget
  const content = await file.slice(0, 128 * 1024).text()
  if (hasBrunoSourceMarkers(content)) return { launcher: 'bruno', mode: 'native_requests' }
  if (hasRecorderSourceMarkers(content)) return { launcher: 'recorder_export' }
  if (hasOpenAPISourceMarkers(content)) return { launcher: 'openapi' }
  return name.endsWith('.yaml') || name.endsWith('.yml') ? { launcher: 'yaml_chooser' } : namedTarget
}

export async function resolveNativeImportRequest(
  files: File[],
  requestID: number,
  isCurrent: (requestID: number) => boolean,
): Promise<NativeImportRequest | null> {
  const usable = files.filter(Boolean)
  if (usable.length === 0) return null
  const nonJunk = usable.filter(file => !importJunkReason(file.webkitRelativePath || file.name))
  const folderPaths = nonJunk.map(file => safeFileLogicalPath(file).toLowerCase())
  const isDroppedFolder = folderPaths.some(path => path.includes('/'))
  if (isDroppedFolder) {
    if (folderPaths.some(path => path.endsWith('.usr')) && folderPaths.some(path => /\.(?:c|java|h|js|usp|cfg)$/.test(path))) {
      return { id: requestID, files: nonJunk, launcher: 'enterprise_archive' }
    }
    if (folderPaths.some(path => /(?:^|\/)opencollection\.ya?ml$/.test(path))) {
      return { id: requestID, files: nonJunk, launcher: 'bruno', mode: 'native_requests' }
    }
    if (folderPaths.some(path => /(?:^|\/)bruno\.json$/.test(path)) && folderPaths.some(path => path.endsWith('.bru'))) {
      return { id: requestID, files: nonJunk, launcher: 'bruno' }
    }
    const jmxFiles = nonJunk.filter(file => file.name.toLowerCase().endsWith('.jmx'))
    if (jmxFiles.length > 0) {
      return { id: requestID, files: jmxFiles, launcher: 'jmeter' }
    }
  }
  const targets = await Promise.all(usable.map(async file => {
    try {
      return await nativeImportTargetForFile(file)
    } catch {
      return nativeImportTargetForFileName(file.name)
    }
  }))
  if (!isCurrent(requestID)) return null
  // Incidental files (a folder's .DS_Store) or plain .txt notes may ride along
  // with a supported primary artifact; prefer specific importers before .txt.
  const supportedIndices = usable
    .map((_, index) => index)
    .filter(index => !importJunkReason(usable[index].webkitRelativePath || usable[index].name) && (isSupportedNativeImportFileName(usable[index].name) || isOpenCollectionFileName(usable[index])))
  const supported = supportedIndices.map(index => targets[index])
  const specificNonTxtIndex = supportedIndices.find(index => !usable[index].name.toLowerCase().endsWith('.txt') && targets[index].launcher !== 'sample')
  const target = supported.find(candidate => candidate.launcher === 'bruno' && candidate.mode === 'native_requests')
    || supported.find(candidate => candidate.launcher === 'bruno')
    || (specificNonTxtIndex !== undefined ? targets[specificNonTxtIndex] : undefined)
    || supported[0]
  if (!target) return null
  // The HAR importer reads a primary and a comparison capture: only HAR files
  // may fill those slots.
  const requestFiles = target.launcher === 'traffic_har'
    ? usable.filter((_file, index) => targets[index].launcher === 'traffic_har')
    : usable
  return { id: requestID, files: requestFiles, ...target }
}
