// Operating-system and version-control files are never import content. This
// mirrors the server's archiveingest.JunkReason, so a picked or dropped folder
// is filtered the same way before upload as an archive is after it.

export type ImportJunkReason = 'operating_system_file' | 'version_control_file' | ''

const systemDirectories = new Set(['__macosx'])
const versionControlDirectories = new Set(['.git', '.svn', '.hg'])
const systemFiles = new Set(['.ds_store', 'thumbs.db', 'ehthumbs.db', 'desktop.ini', 'icon\r'])
const versionControlFiles = new Set(['.gitignore', '.gitattributes', '.gitkeep', '.gitmodules'])

// Why a directory name is bookkeeping (its contents are never content), or ''.
export function importJunkDirectoryReason(name: string): ImportJunkReason {
  const lower = name.toLowerCase()
  if (systemDirectories.has(lower)) return 'operating_system_file'
  if (versionControlDirectories.has(lower)) return 'version_control_file'
  return ''
}

// Why a file's logical path ("Folder/sub/file") is bookkeeping, or ''.
export function importJunkReason(path: string): ImportJunkReason {
  const segments = path.replace(/\\/g, '/').split('/').filter(Boolean)
  const base = segments.pop() || ''
  for (const directory of segments) {
    const reason = importJunkDirectoryReason(directory)
    if (reason) return reason
  }
  const lower = base.toLowerCase()
  if (systemFiles.has(lower) || base.startsWith('._')) return 'operating_system_file'
  if (versionControlFiles.has(lower)) return 'version_control_file'
  return ''
}

export interface VuGenFolderFilterResult {
  keptFiles: File[]
  skippedCount: number
  skippedBytes: number
  skippedReplayHar: File | null
}

const VUGEN_REPLAY_DIR_PATTERN = /^(?:result\d*|results)$/i
const VUGEN_REPLAY_FILE_PATTERN = /\.(?:bak|idx)$|^mdrv.*\.log$|^combined_.*\.c$/i
const VUGEN_REPLAY_BASENAMES = new Set(['output.txt', 'pre_cci.c', 'logfile.log', 'options.txt'])

const normalizeFolderPath = (file: File) => (file.webkitRelativePath || file.name).replace(/\\/g, '/')

function stripTopFolderSegment(path: string): string[] {
  const parts = path.split('/').filter(Boolean)
  return parts.length > 1 ? parts.slice(1) : parts
}

function collectReferencedUsrPaths(usrContent: string): Set<string> {
  const refs = new Set<string>()
  const addRef = (raw: string) => {
    const cleaned = raw.trim().replace(/\\/g, '/').replace(/^["']+|["']+$/g, '').replace(/^\.\//, '').toLowerCase()
    if (!cleaned) return
    refs.add(cleaned)
    const base = cleaned.split('/').filter(Boolean).pop()
    if (base) refs.add(base)
  }
  const fileTokenPattern = /([A-Za-z0-9_.\-/\\]+\.(?:c|h|dat|csv|txt|har|xml|json|ini|cfg|usr|jmx|zip|jar|log|bak|idx|usp|java|js|ts))/gi
  let currentSection = ''
  for (const line of usrContent.split(/\r?\n/)) {
    const sectionMatch = /^\[([^\]]+)\]$/.exec(line.trim())
    if (sectionMatch) {
      currentSection = sectionMatch[1].trim().toLowerCase()
      continue
    }
    const eqIndex = line.indexOf('=')
    if (eqIndex >= 0) {
      const lhs = line.slice(0, eqIndex)
      const rhs = line.slice(eqIndex + 1)
      addRef(rhs)
      if (!rhs.trim() && (currentSection === 'extrafiles' || currentSection === 'manuallyextrafiles')) addRef(lhs)
    }
    for (const match of line.matchAll(fileTokenPattern)) addRef(match[1])
  }
  return refs
}

function isUnreferencedVuGenReplayArtifact(relativeSegments: string[], referencedPaths: Set<string>): boolean {
  if (relativeSegments.length === 0) return false
  const relativePath = relativeSegments.join('/').toLowerCase()
  const baseName = relativeSegments[relativeSegments.length - 1].toLowerCase()
  if (referencedPaths.has(relativePath) || referencedPaths.has(baseName)) return false
  return relativeSegments.slice(0, -1).some(seg => VUGEN_REPLAY_DIR_PATTERN.test(seg))
    || VUGEN_REPLAY_FILE_PATTERN.test(baseName)
    || VUGEN_REPLAY_BASENAMES.has(baseName)
    || (relativeSegments.length === 1 && baseName === 'replay.har')
}

/**
 * Filter OS/VCS junk and unreferenced VuGen local replay output (result1/,
 * snapshot_*.xml, *.bak, *.idx, mdrv*.log, output.txt, pre_cci.c, root replay.har)
 * before folder upload so 200+ MiB working directories stay within upload limits.
 */
export async function filterVuGenFolderFiles(pickedFiles: File[]): Promise<VuGenFolderFilterResult> {
  const nonJunkFiles = pickedFiles.filter(file => !importJunkReason(normalizeFolderPath(file)))
  const rootUsrFiles = nonJunkFiles.filter(file => {
    const rel = stripTopFolderSegment(normalizeFolderPath(file))
    return rel.length <= 1 && file.name.toLowerCase().endsWith('.usr')
  })
  const referencedPaths = new Set<string>()
  if (rootUsrFiles.length === 1 && typeof rootUsrFiles[0].text === 'function') {
    try {
      const usrText = await rootUsrFiles[0].text()
      for (const item of collectReferencedUsrPaths(usrText)) referencedPaths.add(item)
    } catch {
      // Ignore read errors and fall back to default replay artifact exclusion rules.
    }
  }

  const keptFiles: File[] = []
  let skippedCount = 0
  let skippedBytes = 0
  let skippedReplayHar: File | null = null

  for (const file of nonJunkFiles) {
    const relSegments = stripTopFolderSegment(normalizeFolderPath(file))
    if (isUnreferencedVuGenReplayArtifact(relSegments, referencedPaths)) {
      skippedCount += 1
      skippedBytes += file.size
      if (relSegments.length === 1 && relSegments[0].toLowerCase() === 'replay.har' && !skippedReplayHar) {
        skippedReplayHar = file
      }
      continue
    }
    keptFiles.push(file)
  }

  return { keptFiles, skippedCount, skippedBytes, skippedReplayHar }
}
