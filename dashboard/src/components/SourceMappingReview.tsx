import TooltipButton from './ux/TooltipButton'
import LazyLoadBoundary from './LazyLoadBoundary'
import ImportReviewSectionHeader from './ImportReviewSectionHeader'
import { MappingReviewDetails, SourceMapPopupDialog } from './MappingReviewDetails'
import { useMappingReviewState } from './useMappingReviewState'
import { scriptHasSourceOnlyReview, sourceReviewIsSourceOnly } from './sourceReviewDomain'
import { decisionMatches, type MappingReviewState } from './sourceMappingReviewState'
import { Suspense, lazy, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { useVirtualizer, type VirtualItem } from '@tanstack/react-virtual'

import {
  type JavaVuserSourceManifest,
  type ScriptDefinition,
  type SourceReview,
  type SourceReviewFile,
  type SourceReviewMapping,
} from '../types/scripts'
import { canCopyTextToClipboard, copyTextToClipboard } from '../utils/clipboardUtils'
import { downloadTextFile } from '../utils/fileUtils'
import CodeLineWrapToggle from './CodeLineWrapToggle'
import { shouldWrapScriptJsonLines } from './scriptEditorJsonModel'
import { useCodeLineWrapPreference } from './codeLineWrapPreference'
import { scrollMappingRowIntoTableView } from './sourceMappingScroll'
import { buildDslDocument, lineRangeForTargetPath } from './dslJsonPointers'
import { ImportSourceIssueFocusContext, type ImportSourceIssueFocus } from './ImportSourceIssueFocus'
import { type SourceReviewFullText, useSourceReviewFullText } from './useSourceReviewFullText'
import {
  type MappingCategory,
  type SourceFilePathResolver,
  computeCoverage,
  createSourceFilePathResolver,
  dslLineStatus,
  lineStatusForSource,
  mappingForDslLine,
  mappingForSourceLine,
  mappingMatchesFile,
  resolveSourceFilePath,
  statusCategory,
} from './sourceMappingModel'
import './SourceMappingReview.css'
import { formatDateTime } from '../utils/dateTime'

// CodeMirror is only needed inside this review surface, so keep it out of the
// main bundle.
const LinkedCodePane = lazy(() => import('./LinkedCodePane'))

type SortField = 'source' | 'function' | 'target' | 'status'
type SortDirection = 'asc' | 'desc'

interface Props {
  baselineScript?: ScriptDefinition | null
  onChangeReview?: (state: MappingReviewState) => void
  draftDirty?: boolean
  repairPaths?: string[]
  onRepairTarget?: (path: string) => void
  onEditTarget?: (path: string) => void
  focusRequestId?: number
  focusedSourceFile?: string
  focusedMappingId?: string
  onSelectMapping?: (mapping: SourceReviewMapping | null) => void
  id?: string
  onToggleWorkspaceMaximized?: () => void
  /** Project the review's full source texts load from; defaults to the script's. */
  projectId?: string
  showTitle?: boolean
  sourceReview?: SourceReview | null
  script?: ScriptDefinition | null
  title?: string
  workspaceMaximized?: boolean
}

// CSS class names for category chips/gutters (reuses the existing status styles).
const CATEGORY_CLASS: Record<string, string> = {
  converted: 'converted',
  preserved: 'preserved',
  review: 'review_only',
  unsupported: 'unsupported',
}

function normalizeMappings(sourceReview?: SourceReview | null): SourceReviewMapping[] {
  return (sourceReview?.mappings || []).filter(mapping => mapping && mapping.id)
}

function normalizeFiles(sourceReview?: SourceReview | null): SourceReviewFile[] {
  return (sourceReview?.source_files || []).filter(file => file && file.path)
}

function objectValue(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null
}

function javaVuserSourceManifest(script?: ScriptDefinition | null): JavaVuserSourceManifest | null {
  const preserved = script?.metadata?.import?.preserved
  const reviewArtifact = objectValue(preserved?.review_artifact)
  const metadata = objectValue(reviewArtifact?.metadata)
  const manifest = objectValue(metadata?.java_source_manifest)
  if (
    manifest?.contract !== 'apexload.java_vuser.source_manifest.v1' ||
    typeof manifest.digest !== 'string' ||
    typeof manifest.file_count !== 'number' ||
    typeof manifest.total_bytes !== 'number'
  ) {
    return null
  }
  return manifest as unknown as JavaVuserSourceManifest
}

function findSourceFile(
  files: SourceReviewFile[],
  path: string | undefined,
  pathResolver: SourceFilePathResolver,
) {
  if (!path) return files[0] || null
  const resolvedPath = resolveSourceFilePath(path, pathResolver)
  return resolvedPath ? files.find(file => file.path === resolvedPath) || null : null
}

function findExactSourceFile(files: SourceReviewFile[], path: string | undefined) {
  if (!path) return null
  return files.find(file => file.path === path) || null
}

function findFirstMappingForFile(
  mappings: SourceReviewMapping[],
  filePath: string | undefined,
  pathResolver: SourceFilePathResolver,
) {
  return mappings.find(mapping => mappingMatchesFile(mapping, filePath, pathResolver)) || null
}

function issueSourceTarget(
  focus: ImportSourceIssueFocus,
  files: SourceReviewFile[],
  mappings: SourceReviewMapping[],
  pathResolver: SourceFilePathResolver,
) {
  const evidence = `${focus.source} ${focus.description}`
  const source = focus.source.toLowerCase()
  const exactFile = files.find(file => source.includes(file.path.toLowerCase()))
  const basenameMatches = files.filter(file => source.includes(file.path.split('/').pop()!.toLowerCase()))
  const file = exactFile || (basenameMatches.length === 1 ? basenameMatches[0] : files.length === 1 ? files[0] : null)
  const lineText = /\bline\s*:?\s*(\d+)\b/i.exec(evidence)?.[1] || /:(\d+)\b/.exec(focus.source)?.[1]
  const line = lineText ? Number(lineText) : 0
  const validLine = file && line > 0 && line <= (file.full_lines || sourceTextLineCount(file.content, file.truncated)) ? line : 0
  // Several unrelated mappings can share a source line. Only select a mapping
  // when the finding explicitly identifies it; otherwise show the source line.
  const mapping = mappings.find(item =>
    (focus.source === item.id || focus.source.includes(`mapping:${item.id}`))
    && (!file || mappingMatchesFile(item, file.path, pathResolver))
  )
  const mappedFile = mapping?.source_file ? findSourceFile(files, mapping.source_file, pathResolver) : null
  return { file: file || mappedFile, line: validLine, mapping }
}

function compareText(a: string, b: string, direction: SortDirection) {
  const result = a.localeCompare(b)
  return direction === 'asc' ? result : -result
}

function mappingSortValue(mapping: SourceReviewMapping, field: SortField) {
  switch (field) {
    case 'function':
      return mapping.function || ''
    case 'target':
      return mapping.target_path || mapping.target_name || ''
    case 'status':
      return `${mapping.status || ''}:${mapping.support_mode || ''}`
    default:
      return `${mapping.source_file || ''}:${String(mapping.start_line || 0).padStart(8, '0')}`
  }
}

function formatStatusLabel(status?: string) {
  return (status || 'review').replace(/_/g, ' ')
}

function formatSupportModeLabel(mode?: string) {
  return (mode || '').replace(/_/g, ' ')
}

function supportModeClass(mode?: string) {
  switch ((mode || '').trim().toLowerCase()) {
    case 'external_required':
      return 'external-required'
    default:
      return ''
  }
}

function formatSourceRange(mapping?: SourceReviewMapping | null) {
  if (!mapping) return 'No mapping selected'
  if (!mapping.start_line) return mapping.source_file || 'Source'
  if (mapping.end_line && mapping.end_line !== mapping.start_line) {
    return `${mapping.source_file}:${mapping.start_line}-${mapping.end_line}`
  }
  return `${mapping.source_file}:${mapping.start_line}`
}

function targetSectionLabel(targetPath?: string): 'Init' | 'Actions' | 'Teardown' | 'Configuration' | null {
  const trimmed = (targetPath || '').trim()
  if (/^config(?:\[|\.|$)/.test(trimmed)) return 'Configuration'
  if (/^init(?:\[|\.|$)/.test(trimmed)) return 'Init'
  if (/^actions(?:\[|\.|$)/.test(trimmed)) return 'Actions'
  if (/^teardown(?:\[|\.|$)/.test(trimmed)) return 'Teardown'
  return null
}

// A configuration element (a JMeter test plan, header manager or cookie
// manager) can shape the script as a whole without one destination field. Its
// mapping is converted, not review-only, and its notes say where values went.
function isWholeConfigMapping(mapping: SourceReviewMapping): boolean {
  return mapping.target_kind === 'config' && !mapping.target_path
}

// A whole-config mapping's target_name is the source element's own name
// (Test Plan), not a destination, so it never labels the target.
function mappingTargetLabel(mapping: SourceReviewMapping): string {
  if (mapping.target_path) return mapping.target_path
  return isWholeConfigMapping(mapping) ? 'script configuration' : mapping.target_name || 'review-only'
}

// A truncated preview ends with this marker, which is not source.
const TRUNCATED_PREVIEW_MARKER = '\n\n[truncated for source review]'

/** Lines of source a review file's text holds, as the code view counts them. */
function sourceTextLineCount(text: string, truncated?: boolean) {
  return withoutPreviewMarker(text, truncated).split(/\r\n|\r|\n/).length
}

/** A review file's text without the preview marker: only the source it holds. */
function withoutPreviewMarker(text: string, truncated?: boolean) {
  return truncated && text.endsWith(TRUNCATED_PREVIEW_MARKER) ? text.slice(0, -TRUNCATED_PREVIEW_MARKER.length) : text
}

// Files larger than this are never kept in full (sourceview.MaxFullTextBytes).
const MAX_FULL_TEXT_BYTES = 16 << 20

/** What the source pane says about text it cannot show yet, or at all. */
function sourceTextLimitNote(
  file: SourceReviewFile | null,
  fullText: SourceReviewFullText,
  loadedLines: number,
  line: number | undefined,
  hasProject: boolean,
) {
  if (!file?.truncated) return ''
  if (fullText.status === 'loading') {
    return `Loading all ${(file.full_lines || 0).toLocaleString()} lines of ${file.path}. Until then this shows the first ${loadedLines.toLocaleString()}.`
  }
  if (!line || line <= loadedLines) return ''
  if (fullText.status === 'ready') return `Line ${line.toLocaleString()} is past the end of ${file.path}, which has ${loadedLines.toLocaleString()} lines.`
  const past = `Line ${line.toLocaleString()} is past the first ${loadedLines.toLocaleString()} lines kept of ${file.path}`
  if (fullText.status === 'unavailable') return `${past}, and the full file could not be loaded: ${fullText.message}`
  if (file.full_sha256 && !hasProject) return `${past}. The full file is stored with its project, which this view does not name.`
  if ((file.original_bytes || 0) > MAX_FULL_TEXT_BYTES) return `${past}. The file is too large to keep in full (over 16 MB); inspect it in the original source.`
  return `${past}. This import kept only the preview; inspect the line in the original source.`
}

/** Why "Copy" can only copy a truncated file's preview, as the pane's note words it. */
function retainedPreviewCopyTitle(file: SourceReviewFile, fullText: SourceReviewFullText, hasProject: boolean) {
  const copies = 'copies the retained preview.'
  if (fullText.status === 'loading') return `The full file is still loading; ${copies}`
  if (fullText.status === 'unavailable') return `The full file could not be loaded (${fullText.message}); ${copies}`
  if (file.full_sha256 && !hasProject) return `The full file is stored with its project, which this view does not name; ${copies}`
  if ((file.original_bytes || 0) > MAX_FULL_TEXT_BYTES) return `Full source file exceeds the 16 MiB review retention limit; ${copies}`
  return `This import kept only a preview of the file; ${copies}`
}

function excerptFromText(text: string, startLine?: number, endLine?: number) {
  if (!text || !startLine) return ''
  const lines = text.split('\n')
  const start = Math.max(1, startLine)
  const end = Math.max(start, endLine || startLine)
  return lines.slice(start - 1, end).join('\n')
}

function PaneFallback() {
  return <div className="source-map-empty">Loading code view…</div>
}

const COVERAGE_TOOLTIPS: Record<string, string> = {
  converted: 'Source mappings that were converted into executable generated DSL.',
  preserved: 'Source mappings preserved as supporting evidence, contributors, metadata, assertions, extractors, headers, timers, or data elements.',
  review: 'Source mappings kept for reviewer attention, including review-only constructs or coarse ranges where exact child spans were unavailable.',
  unsupported: 'Source mappings that could not be converted into executable DSL and need manual review before relying on the script.',
  dslWithoutOrigin: 'Generated DSL actions, parameters, or data sources with no traceable source mapping.',
}

export default function SourceMappingReview({
  baselineScript, onChangeReview, draftDirty, onRepairTarget, repairPaths,
  focusRequestId = 0,
  focusedMappingId = '',
  focusedSourceFile = '',
  onSelectMapping,
  id,
  onToggleWorkspaceMaximized,
  projectId: projectIdProp,
  showTitle = true,
  sourceReview,
  script: providedScript,
  title = 'Source Mapping',
  workspaceMaximized = false,
}: Props) {
  const sourceOnly = sourceReviewIsSourceOnly(sourceReview) || scriptHasSourceOnlyReview(providedScript)
  const script = sourceOnly ? null : providedScript
  const [wrapLines, setWrapLines] = useCodeLineWrapPreference()
  const files = useMemo(() => normalizeFiles(sourceReview), [sourceReview])
  const mappings = useMemo(() => normalizeMappings(sourceReview), [sourceReview])
  const omittedFiles = useMemo(
    () => (sourceReview?.omitted_source_files || []).filter(path => path),
    [sourceReview],
  )
  const truncatedFiles = files.filter(file => file.truncated)
  // A truncated file with a stored full text opens in full, so only the rest
  // stay limited to their preview.
  const previewOnlyFiles = truncatedFiles.filter(file => !file.full_sha256)
  const isJavaVuserReview = script?.protocol?.trim().toLowerCase() === 'java_vuser'
  const javaSourceManifest = javaVuserSourceManifest(script)
  const sourceFilePaths = useMemo(() => files.map(file => file.path), [files])
  // Omitted paths still participate in identity resolution. Otherwise a
  // mapping whose canonical file was omitted from the bounded preview could
  // basename-fallback to a captured backup and display the wrong source.
  const resolutionFilePaths = useMemo(
    () => [...sourceFilePaths, ...omittedFiles],
    [omittedFiles, sourceFilePaths],
  )
  const sourcePathResolver = useMemo(
    () => createSourceFilePathResolver(resolutionFilePaths),
    [resolutionFilePaths],
  )
  const omittedJavaFiles = omittedFiles.filter(path => path.trim().toLowerCase().endsWith('.java'))
  const truncatedJavaFiles = truncatedFiles.filter(file => file.path.trim().toLowerCase().endsWith('.java'))
  const unaccountedFiles = Math.max(0, (sourceReview?.total_source_files || 0) - files.length - omittedFiles.length)
  const isBoundedJavaPreview = isJavaVuserReview && (
    omittedJavaFiles.length > 0 ||
    truncatedJavaFiles.length > 0
  )
  const sourceFileOptions = files
  const [selectedMappingId, setSelectedMappingId] = useState('')
  const [selectedFilePath, setSelectedFilePath] = useState('')
  const sourceIssueFocus = useContext(ImportSourceIssueFocusContext)
  const [unmappedIssueFocus, setUnmappedIssueFocus] = useState<{ filePath: string; line: number; title: string } | null>(null)
  // A reviewer may explicitly inspect a captured file even when an ambiguous
  // mapping cannot be attributed to it. Keep that choice separate from the
  // mapping-driven selection so the synchronization effect does not
  // immediately snap back to the first unresolved mapping.
  const [inspectedUnmappedFilePath, setInspectedUnmappedFilePath] = useState('')
  const [filter, setFilter] = useState('')
  const [categoryFilter, setCategoryFilter] = useState<MappingCategory | ''>('')
  const [sortField, setSortField] = useState<SortField>('source')
  const [sortDirection, setSortDirection] = useState<SortDirection>('asc')
  const [copied, setCopied] = useState<'source-excerpt' | 'source-full' | 'dsl-excerpt' | 'dsl-full' | ''>('')
  const [exportError, setExportError] = useState('')
  const [isTableCollapsed, setIsTableCollapsed] = useState(true)
  const [storedMaximizedPane, setMaximizedPane] = useState<'source' | 'dsl' | null>(null)
  const maximizedPane = sourceOnly ? null : storedMaximizedPane
  const [destinationView, setDestinationView] = useState<'current' | 'baseline'>('current')
  const [contextOnly, setContextOnly] = useState(false)
  const [sourceRevealRequestId, setSourceRevealRequestId] = useState(1)
  const [destinationRevealRequestId, setDestinationRevealRequestId] = useState(1)
  const [lastSelectionOrigin, setLastSelectionOrigin] = useState<'source' | 'dsl' | null>(null)
  const [storedNoOriginTarget, setNoOriginTarget] = useState('')
  const noOriginTarget = sourceOnly ? '' : storedNoOriginTarget
  const [showNoOrigin, setShowNoOrigin] = useState(false)
  const [showViewOptions, setShowViewOptions] = useState(false)
  const [showStatusHelp, setShowStatusHelp] = useState(false)
  const keyboardSelection = useRef(false)
  const openingScript = useRef(script)
  const identity = useMappingReviewState(script, baselineScript || openingScript.current, sourceReview)
  const effectiveMappings = useMemo(() => sourceOnly ? mappings : mappings.map(mapping => ({ ...mapping, target_path: identity.resolved[mapping.id]?.path })), [mappings, identity.resolved, sourceOnly])
  const acknowledgedMappingIds = useMemo(() => new Set(mappings.filter(mapping => identity.state && decisionMatches(identity.state.decisions[mapping.id], identity.state, identity.resolved[mapping.id]) && identity.state.decisions[mapping.id]?.outcome === 'acknowledged').map(mapping => mapping.id)), [mappings, identity.state, identity.resolved])
  const tableWrapRef = useRef<HTMLDivElement | null>(null)
  const reviewRootRef = useRef<HTMLElement | null>(null)
  const codePanelsRef = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    const panels = codePanelsRef.current
    const review = reviewRootRef.current
    if (!panels || !review) return
    const importReview = panels.closest('.script-import-review-preview-aside, .lr-result')
    if (importReview) {
      // Import review scrolls inside the center pane (.main-content) rather than
      // a fixed-height editor. Measure the scroll-invariant room from the panels'
      // unscrolled top down to near the bottom of the center pane so the code
      // windows fill the available pane by default without stretching on scroll.
      let frame = 0
      const scroller = panels.closest<HTMLElement>('.main-content')
      const importRoot = importReview.closest<HTMLElement>('.lr-import, .import-review-layout') || importReview
      const ancestorChain = () => {
        const nodes: HTMLElement[] = []
        let current: HTMLElement | null = panels.parentElement
        const boundary = scroller || importRoot
        while (current) {
          nodes.push(current)
          if (current === boundary) break
          current = current.parentElement
        }
        return nodes
      }
      const measure = () => {
        frame = 0
        const bounds = panels.getBoundingClientRect()
        if (bounds.width === 0) return
        let roomPx: number
        if (scroller) {
          const scrollerBounds = scroller.getBoundingClientRect()
          const unscrolledTop = bounds.top - scrollerBounds.top + scroller.scrollTop
          let trailingBottom = 0
          let node: HTMLElement | null = panels.parentElement
          while (node) {
            const cs = window.getComputedStyle(node)
            trailingBottom += (parseFloat(cs.paddingBottom) || 0) + (parseFloat(cs.borderBottomWidth) || 0)
            if (node === scroller) break
            trailingBottom += parseFloat(cs.marginBottom) || 0
            node = node.parentElement
          }
          roomPx = Math.max(0, Math.floor(scroller.clientHeight - unscrolledTop - Math.max(24, trailingBottom) - 1))
        } else {
          const unscrolledTop = bounds.top + window.scrollY
          roomPx = Math.max(0, Math.floor(window.innerHeight - unscrolledTop - 24))
        }
        const room = `${roomPx}px`
        if (panels.style.getPropertyValue('--source-map-panels-room') !== room) {
          panels.style.setProperty('--source-map-panels-room', room)
        }
      }
      const schedule = () => { if (!frame) frame = requestAnimationFrame(measure) }
      const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(schedule)
      const mutations = typeof MutationObserver === 'undefined' ? null : new MutationObserver(() => {
        observeSiblings()
        schedule()
      })
      const observeSiblings = () => {
        observer?.disconnect()
        mutations?.disconnect()
        if (scroller) observer?.observe(scroller)
        for (const host of ancestorChain()) {
          mutations?.observe(host, { childList: true })
          for (const child of Array.from(host.children)) {
            if (child !== panels && !child.contains(panels)) observer?.observe(child)
          }
        }
        if (tableWrapRef.current) observer?.observe(tableWrapRef.current)
      }
      observeSiblings()
      window.addEventListener('resize', schedule)
      measure()
      return () => {
        observer?.disconnect()
        mutations?.disconnect()
        window.removeEventListener('resize', schedule)
        cancelAnimationFrame(frame)
        panels.style.removeProperty('--source-map-panels-room')
      }
    }
    const editorMetadata = panels.closest('.imported-metadata-section')
    if (!editorMetadata) return
    // The Script Editor mounts Source Mapping inside a scrollable center document
    // (.source-map-review) so banners, filters, and mapping tables stay reachable.
    // Measure the remaining room inside that pane so .source-map-panels gets a
    // definite height and both code columns scroll independently.
    let frame = 0
    const measure = () => {
      frame = 0
      const bounds = panels.getBoundingClientRect()
      if (bounds.width === 0) return
      const origin = review.getBoundingClientRect().top + review.clientTop - review.scrollTop
      const paddingBottom = parseFloat(window.getComputedStyle(review).paddingBottom) || 0
      const room = `${Math.max(0, Math.floor(review.clientHeight - (bounds.top - origin) - paddingBottom - 1))}px`
      if (panels.style.getPropertyValue('--source-map-panels-room') !== room) {
        panels.style.setProperty('--source-map-panels-room', room)
      }
    }
    const schedule = () => { if (!frame) frame = requestAnimationFrame(measure) }
    const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(schedule)
    const observeSiblings = () => {
      if (!observer) return
      observer.disconnect()
      observer.observe(review)
      for (const child of Array.from(review.children)) {
        if (!child.contains(panels)) observer.observe(child)
      }
      if (tableWrapRef.current) observer.observe(tableWrapRef.current)
      const comparison = panels.parentElement
      if (comparison) {
        for (const child of Array.from(comparison.children)) {
          if (child !== panels) observer.observe(child)
        }
      }
    }
    observeSiblings()
    const mutations = typeof MutationObserver === 'undefined' ? null : new MutationObserver(() => {
      observeSiblings()
      schedule()
    })
    mutations?.observe(review, { childList: true })
    if (panels.parentElement) mutations?.observe(panels.parentElement, { childList: true })
    window.addEventListener('resize', schedule)
    measure()
    return () => {
      observer?.disconnect()
      mutations?.disconnect()
      window.removeEventListener('resize', schedule)
      cancelAnimationFrame(frame)
      panels.style.removeProperty('--source-map-panels-room')
    }
  }, [files.length, mappings.length, sourceOnly, isTableCollapsed])
  const rowRefs = useRef<Record<string, HTMLTableRowElement | null>>({})
  const lastTableScrollFocusRequestRef = useRef<number | null>(null)
  // A focus request (an issue's source, or a mapping or file the caller names)
  // is applied while rendering, keyed by the revision it carries. Applying it
  // in an effect raced the selection-sync effect: StrictMode runs effects
  // twice on mount, and the second run of that effect, reading the
  // pre-focus selection, overwrote the focused mapping.
  const [appliedIssueFocusRevision, setAppliedIssueFocusRevision] = useState<number | null>(null)
  const [appliedFocusRequestId, setAppliedFocusRequestId] = useState<number | null>(null)
  if (sourceIssueFocus && appliedIssueFocusRevision !== sourceIssueFocus.revision) {
    setAppliedIssueFocusRevision(sourceIssueFocus.revision)
    const target = issueSourceTarget(sourceIssueFocus, files, mappings, sourcePathResolver)
    setUnmappedIssueFocus(target.mapping ? null : { filePath: target.file?.path || '', line: target.line, title: sourceIssueFocus.title })
    setInspectedUnmappedFilePath('')
    setSelectedMappingId(target.mapping?.id || '')
    setSelectedFilePath(target.file?.path || '')
    setCategoryFilter('')
    setFilter('')
    setNoOriginTarget('')
    setLastSelectionOrigin(null)
    setSourceRevealRequestId(value => value + 1)
    setDestinationRevealRequestId(value => value + 1)
    setCopied('')
  } else if (!sourceIssueFocus && (focusedMappingId || focusedSourceFile) && appliedFocusRequestId !== focusRequestId) {
    const requestedFile = focusedSourceFile ? findSourceFile(files, focusedSourceFile, sourcePathResolver) : null
    const nextMapping = focusedMappingId
      ? mappings.find(mapping => mapping.id === focusedMappingId)
      : requestedFile ? findFirstMappingForFile(mappings, requestedFile.path, sourcePathResolver) : undefined
    // A request for a mapping or file not loaded yet waits for them.
    if (nextMapping || requestedFile) {
      setAppliedFocusRequestId(focusRequestId)
      const nextFile = requestedFile || (nextMapping?.source_file ? findSourceFile(files, nextMapping.source_file, sourcePathResolver) : null)
      setInspectedUnmappedFilePath(nextMapping ? '' : nextFile?.path || '')
      setSelectedMappingId(nextMapping?.id || '')
      setSelectedFilePath(nextFile?.path || '')
      setCategoryFilter('')
      setFilter('')
      setNoOriginTarget('')
      setLastSelectionOrigin(null)
      setSourceRevealRequestId(value => value + 1)
      setDestinationRevealRequestId(value => value + 1)
      setCopied('')
    }
  }

  const selectedMapping = useMemo(
    () => mappings.find(mapping => mapping.id === selectedMappingId) || null,
    [mappings, selectedMappingId],
  )
  useEffect(() => {
    onSelectMapping?.(noOriginTarget ? null : selectedMapping)
  }, [onSelectMapping, selectedMapping, noOriginTarget, appliedFocusRequestId, appliedIssueFocusRevision])
  useEffect(() => () => {
    onSelectMapping?.(null)
  }, [onSelectMapping])
  const selectedFile = useMemo(
    () => unmappedIssueFocus && !unmappedIssueFocus.filePath ? null : selectedFilePath
      ? findExactSourceFile(files, selectedFilePath)
      : findSourceFile(files, selectedMapping?.source_file, sourcePathResolver),
    [files, selectedFilePath, selectedMapping?.source_file, sourcePathResolver, unmappedIssueFocus],
  )
  // A truncated file a mapping opens loads its full text when selected, so any
  // mapped line can be shown. Until then (or without it) the pane keeps the
  // preview.
  const projectId = projectIdProp || providedScript?.project_id || baselineScript?.project_id
  const fullText = useSourceReviewFullText(projectId, selectedFile)
  const sourceText = fullText.status === 'ready' ? fullText.content : selectedFile?.content || ''
  const loadedSourceLines = fullText.status === 'ready' ? fullText.lines : sourceTextLineCount(sourceText, selectedFile?.truncated)
  // The selection may only exist in the full text, so reveal it once that
  // text arrives unless the user already selected a line within the preview.
  const fullTextReadyKey = fullText.status === 'ready' && selectedFile ? `${selectedFile.path}:${selectedFile.full_sha256}` : ''
  const [revealedFullTextKey, setRevealedFullTextKey] = useState('')
  if (fullTextReadyKey && fullTextReadyKey !== revealedFullTextKey) {
    setRevealedFullTextKey(fullTextReadyKey)
    const previewLineCount = selectedFile ? sourceTextLineCount(selectedFile.content, selectedFile.truncated) : 0
    const targetSourceLine = unmappedIssueFocus && selectedFile?.path === unmappedIssueFocus.filePath && unmappedIssueFocus.line
      ? unmappedIssueFocus.line
      : selectedMapping?.start_line || 0
    if (lastSelectionOrigin !== 'source' || targetSourceLine > previewLineCount) {
      setSourceRevealRequestId(value => value + 1)
    }
  }

  const destinationScript = destinationView === 'baseline' ? identity.state?.snapshot : script
  const dslDocument = useMemo(() => (destinationScript ? buildDslDocument(destinationScript) : null), [destinationScript])
  const dslStatus = useMemo(
    () => (dslDocument ? dslLineStatus(dslDocument.ranges, destinationView === 'baseline' ? mappings : effectiveMappings) : { lines: new Map<number, never>(), withoutOrigin: [] }),
    [dslDocument, mappings, effectiveMappings, destinationView],
  )
  const coverage = useMemo(
    () => computeCoverage(mappings, dslStatus.withoutOrigin.length),
    [mappings, dslStatus.withoutOrigin.length],
  )
  const sourceGutter = useMemo(
    () => lineStatusForSource(mappings, selectedFile?.path, sourcePathResolver),
    [mappings, selectedFile, sourcePathResolver],
  )

  useEffect(() => {
    if (unmappedIssueFocus) {
      if (selectedMappingId) setSelectedMappingId('')
      if (selectedFilePath !== unmappedIssueFocus.filePath) setSelectedFilePath(unmappedIssueFocus.filePath)
      return
    }
    const inspectedFile = inspectedUnmappedFilePath
      ? findExactSourceFile(sourceFileOptions, inspectedUnmappedFilePath)
      : null
    const inspectedFileMapping = inspectedFile
      ? findFirstMappingForFile(mappings, inspectedFile.path, sourcePathResolver)
      : null

    if (inspectedFile && !inspectedFileMapping) {
      if (selectedMappingId) {
        setSelectedMappingId('')
      }
      if (selectedFilePath !== inspectedFile.path) {
        setSelectedFilePath(inspectedFile.path)
      }
      return
    }

    if (inspectedUnmappedFilePath) {
      setInspectedUnmappedFilePath('')
    }

    const selectedStillExists = selectedMappingId && mappings.some(mapping => mapping.id === selectedMappingId)
    const nextMapping = inspectedFileMapping || (selectedStillExists
      ? mappings.find(mapping => mapping.id === selectedMappingId) || null
      : mappings.find(mapping => mapping.id === focusedMappingId) || mappings[0] || null)

    if ((nextMapping?.id || '') !== selectedMappingId) {
      setSelectedMappingId(nextMapping?.id || '')
    }

    const selectedOption = selectedFilePath
      ? findExactSourceFile(sourceFileOptions, selectedFilePath)
      : null
    const nextMappingFile = nextMapping?.source_file
      ? findSourceFile(sourceFileOptions, nextMapping.source_file, sourcePathResolver)
      : null
    const selectionIsAligned = nextMapping
      ? selectedOption !== null && nextMappingFile !== null && selectedOption.path === nextMappingFile.path
      : selectedOption !== null
    if (!selectionIsAligned) {
      const nextFile = nextMapping?.source_file
        ? nextMappingFile || undefined
        : sourceFileOptions[0]
      setSelectedFilePath(nextFile?.path || '')
    }
  }, [
    inspectedUnmappedFilePath,
    focusedMappingId,
    mappings,
    selectedFilePath,
    selectedMappingId,
    unmappedIssueFocus,
    sourcePathResolver,
    sourceFileOptions,
  ])

  const filteredMappings = useMemo(() => {
    const needle = filter.trim().toLowerCase()
    let next = mappings
    if (categoryFilter) {
      next = next.filter(mapping => statusCategory(mapping.status) === categoryFilter)
    }
    if (needle) {
      next = next.filter(mapping => [
        mapping.source_file,
        mapping.function,
        mapping.target_path,
        mapping.target_name,
        mapping.status,
        mapping.support_mode,
        mapping.notes,
        acknowledgedMappingIds.has(mapping.id) ? 'acknowledged' : '',
        identity.state?.decisions[mapping.id]?.outcome,
        identity.resolved[mapping.id]?.path
      ].some(value => String(value || '').toLowerCase().includes(needle)))
    }
    return [...next].sort((a, b) => compareText(mappingSortValue(a, sortField), mappingSortValue(b, sortField), sortDirection))
  }, [filter, mappings, sortDirection, sortField, categoryFilter, acknowledgedMappingIds, identity.state, identity.resolved])

  // Virtualize the mappings table — a large LoadRunner import can carry thousands of
  // mappings, and rendering one <tr> per mapping would commit thousands of DOM rows.
  // Only virtualize when there are many mappings; small imports (and test fixtures) render
  // the full table so behavior is unchanged. Large LoadRunner imports (thousands of
  // mappings) switch to windowed rendering.
  const virtualizeRows = filteredMappings.length > 100
  const rowVirtualizer = useVirtualizer({
    count: filteredMappings.length,
    getScrollElement: () => tableWrapRef.current,
    estimateSize: () => 44,
    overscan: 12,
  })
  const virtualRows = rowVirtualizer.getVirtualItems()
  const virtualTotalSize = rowVirtualizer.getTotalSize()
  const virtualPaddingTop = virtualRows.length > 0 ? virtualRows[0].start : 0
  const virtualPaddingBottom = virtualRows.length > 0 ? virtualTotalSize - virtualRows[virtualRows.length - 1].end : 0
  const mappingRowsToRender = virtualizeRows
    ? virtualRows.map(virtualRow => ({ mapping: filteredMappings[virtualRow.index], virtualItem: virtualRow }))
    : filteredMappings.map(mapping => ({ mapping, virtualItem: null as VirtualItem | null }))

  const selectMapping = useCallback((mapping: SourceReviewMapping | null, origin?: 'source' | 'dsl') => {
    if (!mapping) return
    onSelectMapping?.(mapping)
    const nextFile = mapping.source_file ? findSourceFile(files, mapping.source_file, sourcePathResolver) : null
    const switchingSourceFile = Boolean(nextFile && nextFile.path !== selectedFile?.path)
    setUnmappedIssueFocus(null)
    setInspectedUnmappedFilePath('')
    setSelectedMappingId(mapping.id)
    setNoOriginTarget('')
    setLastSelectionOrigin(origin ?? null)
    if (origin === 'source') {
      if (switchingSourceFile) setSourceRevealRequestId(value => value + 1)
      setDestinationRevealRequestId(value => value + 1)
    } else if (origin === 'dsl') {
      setSourceRevealRequestId(value => value + 1)
    } else {
      setSourceRevealRequestId(value => value + 1)
      setDestinationRevealRequestId(value => value + 1)
    }
    if (mapping.source_file) {
      setSelectedFilePath(nextFile?.path || '')
    }
    setCopied('')
  }, [files, onSelectMapping, selectedFile?.path, sourcePathResolver])

  useEffect(() => {
    const hasNewFocusRequest = !!focusedMappingId && lastTableScrollFocusRequestRef.current !== focusRequestId
    const idToScroll = hasNewFocusRequest ? focusedMappingId : selectedMappingId
    if (hasNewFocusRequest) {
      lastTableScrollFocusRequestRef.current = focusRequestId
    }
    if (!idToScroll || isTableCollapsed) return
    if (virtualizeRows) {
      const index = filteredMappings.findIndex(mapping => mapping.id === idToScroll)
      // Bring the row into the virtual window first; once rendered, the rAF below
      // fine-tunes with the existing centering helper.
      if (index >= 0) rowVirtualizer.scrollToIndex(index, { align: 'auto' })
    }
    window.requestAnimationFrame(() => {
      const tableWrap = tableWrapRef.current
      const row = rowRefs.current[idToScroll]
      if (tableWrap && row) {
        scrollMappingRowIntoTableView(tableWrap, row)
        if (keyboardSelection.current) { row.querySelector<HTMLButtonElement>('[data-mapping-select]')?.focus({ preventScroll: true }); keyboardSelection.current = false }
      }
    })
  }, [focusedMappingId, focusRequestId, isTableCollapsed, selectedMappingId, filteredMappings, rowVirtualizer, virtualizeRows])

  const toggleCategoryFilter = (category: MappingCategory) => {
    setIsTableCollapsed(false)
    setCategoryFilter(current => (current === category ? '' : category))
  }

  const selectSourceFile = (filePath: string) => {
    setUnmappedIssueFocus(null)
    const nextMapping = findFirstMappingForFile(mappings, filePath, sourcePathResolver)
    setInspectedUnmappedFilePath(nextMapping ? '' : filePath)
    setSelectedFilePath(filePath)
    setSelectedMappingId(nextMapping?.id || '')
    onSelectMapping?.(nextMapping || null)
    setNoOriginTarget('')
    setLastSelectionOrigin(null)
    setSourceRevealRequestId(value => value + 1)
    setDestinationRevealRequestId(value => value + 1)
    setCopied('')
  }

  const isNeedsReview = (mapping: SourceReviewMapping) => {
    return ['review', 'unsupported'].includes(statusCategory(mapping.status))
  }

  // csvCell quotes a value, doubling interior quotes (so embedded `"` in
  // imported source fields can't break the row) and prefixing a `'` when the
  // value starts with a spreadsheet formula trigger (CSV/Excel formula injection).
  const csvCell = (value: unknown): string => {
    let s = String(value ?? '')
    if (/^[=+\-@\t\r]/.test(s)) s = `'${s}`
    return `"${s.replace(/"/g, '""')}"`
  }

  const exportCsv = async () => {
    setExportError('')
    const header = (sourceOnly
      ? ['Source File', 'Start Line', 'Function', 'Original Import Path', 'Original Conversion Status', 'Original Support Mode', 'Notes']
      : ['Source File', 'Start Line', 'Function', 'Target Path', 'Status', 'Review Decision', 'Reviewer', 'Reviewed At', 'Review Note', 'Current Target Path', 'Target Identity', 'Support Mode', 'Notes']).join(',')
    const rows = filteredMappings.map(m => {
      const isApproved = acknowledgedMappingIds.has(m.id)
      if (sourceOnly) return [csvCell(m.source_file), m.start_line || '', csvCell(m.function), csvCell(m.target_path), csvCell(m.status), csvCell(m.support_mode), csvCell(m.notes)].join(',')
      return [
        csvCell(m.source_file || ''),
        m.start_line || '',
        csvCell(m.function || ''),
        csvCell(m.target_path || m.target_name || ''),
        csvCell(m.status || ''),
        csvCell(isApproved ? 'acknowledged' : identity.state?.decisions[m.id] ? decisionMatches(identity.state.decisions[m.id], identity.state, identity.resolved[m.id]) ? identity.state.decisions[m.id].outcome : 'stale' : ''),
        csvCell(identity.state?.decisions[m.id]?.reviewer || ''),
        csvCell(identity.state?.decisions[m.id]?.reviewedAt || ''),
        csvCell(identity.state?.decisions[m.id]?.note || ''),
        csvCell(identity.resolved[m.id]?.path || ''),
        csvCell(identity.resolved[m.id]?.status || 'unverified'),
        csvCell(m.support_mode || ''),
        csvCell(m.notes || '')
      ].join(',')
    })
    const csvContent = [header, ...rows].join('\n')
    try {
      await downloadTextFile(
        csvContent,
        `source_mapping_review_${script?.id || 'export'}.csv`,
        'text/csv;charset=utf-8;',
      )
    } catch (cause: unknown) {
      setExportError(cause instanceof Error ? cause.message : 'Unable to export the source mapping CSV.')
    }
  }

  useEffect(() => {
    const handleGlobalKeyDown = (e: KeyboardEvent) => {
      if (!reviewRootRef.current?.contains(document.activeElement) || reviewRootRef.current?.closest('[hidden], [aria-hidden="true"]')) {
        return
      }
      const activeElement = document.activeElement instanceof HTMLElement ? document.activeElement : null
      if (
        activeElement?.isContentEditable ||
        activeElement?.closest('input, textarea, select, [contenteditable="true"]')
      ) {
        return
      }

      if (e.key === '[' || e.key === ']') {
        const reviewItems = filteredMappings.filter(m => isNeedsReview(m) && !acknowledgedMappingIds.has(m.id))
        if (reviewItems.length === 0) return

        const currentIndex = reviewItems.findIndex(m => m.id === selectedMappingId)
        let nextIndex = 0

        if (e.key === ']') {
          nextIndex = currentIndex === -1 ? 0 : (currentIndex + 1) % reviewItems.length
        } else {
          nextIndex = currentIndex === -1 ? reviewItems.length - 1 : (currentIndex - 1 + reviewItems.length) % reviewItems.length
        }
        e.preventDefault()
        selectMapping(reviewItems[nextIndex])
      }
    }
    window.addEventListener('keydown', handleGlobalKeyDown)
    return () => window.removeEventListener('keydown', handleGlobalKeyDown)
  }, [acknowledgedMappingIds, filteredMappings, selectMapping, selectedMappingId])

  const hasReviewContent = files.length > 0 || mappings.length > 0
  useEffect(() => {
    const wrap = tableWrapRef.current
    if (!wrap) return
    const handleRowClick = (event: MouseEvent) => {
      const selection = window.getSelection()
      if (selection && !selection.isCollapsed && selection.toString()) return
      const target = event.target instanceof Element ? event.target : null
      if (!target || target.closest('button, a, input, select, textarea')) return
      const row = target.closest<HTMLTableRowElement>('tbody tr[data-mapping-id]')
      row?.querySelector<HTMLButtonElement>('[data-mapping-select]')?.click()
    }
    wrap.addEventListener('click', handleRowClick)
    return () => wrap.removeEventListener('click', handleRowClick)
  }, [hasReviewContent])

  if (!hasReviewContent) {
    return null
  }

  const handleTableKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if ((e.target as HTMLElement).closest('input, textarea, select, [contenteditable="true"]')) return
    if (['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(e.key)) {
      e.preventDefault()
      if (filteredMappings.length === 0) return

      const currentIndex = filteredMappings.findIndex(m => m.id === selectedMappingId)
      let nextIndex = 0

      if (currentIndex !== -1) {
        if (e.key === 'ArrowUp') {
          nextIndex = currentIndex > 0 ? currentIndex - 1 : 0
        } else {
          nextIndex = currentIndex < filteredMappings.length - 1 ? currentIndex + 1 : filteredMappings.length - 1
        }
      }

      if (e.key === 'Home') nextIndex = 0
      if (e.key === 'End') nextIndex = filteredMappings.length - 1
      keyboardSelection.current = true
      selectMapping(filteredMappings[nextIndex])
    }
  }

  const sourceActiveRange = unmappedIssueFocus && selectedFile?.path === unmappedIssueFocus.filePath && unmappedIssueFocus.line
    ? { startLine: unmappedIssueFocus.line, endLine: unmappedIssueFocus.line }
    : !noOriginTarget && selectedMapping && selectedFile && mappingMatchesFile(selectedMapping, selectedFile.path, sourcePathResolver)
      ? { startLine: selectedMapping.start_line, endLine: selectedMapping.end_line || selectedMapping.start_line }
      : null
  const destinationPath = noOriginTarget || (destinationView === 'baseline' ? selectedMapping?.target_path : selectedMapping ? identity.resolved[selectedMapping.id]?.path : undefined)
  const dslActiveRange = dslDocument ? lineRangeForTargetPath(dslDocument.ranges, destinationPath) : null

  const sourceExcerpt = excerptFromText(sourceText, sourceActiveRange?.startLine, sourceActiveRange?.endLine)
  const sourceTextNote = sourceTextLimitNote(selectedFile, fullText, loadedSourceLines, sourceActiveRange?.startLine, Boolean(projectId))
  const dslExcerpt = excerptFromText(dslDocument?.text || '', dslActiveRange?.startLine, dslActiveRange?.endLine)
  const copySupported = canCopyTextToClipboard()

  const handleSort = (field: SortField) => {
    if (field === sortField) {
      setSortDirection(current => current === 'asc' ? 'desc' : 'asc')
      return
    }
    setSortField(field)
    setSortDirection('asc')
  }

  const copyValue = async (kind: 'source-excerpt' | 'source-full' | 'dsl-excerpt' | 'dsl-full', value: string) => {
    if (!value || !copySupported) return
    // The clipboard takes a copy of any size; the source-retention cap
    // (MAX_FULL_TEXT_BYTES) bounds what the server keeps, not what is copied.
    const ok = await copyTextToClipboard(value)
    setExportError(ok ? '' : 'Could not copy to the clipboard. Select the text and copy it, or download the file instead.')
    setCopied(ok ? kind : '')
  }

  const handleSourceLineClick = (line: number) => {
    selectMapping(mappingForSourceLine(mappings, selectedFile?.path, line, sourcePathResolver), 'source')
  }
  const handleDslLineClick = (line: number) => {
    if (!dslDocument) return
    selectMapping(mappingForDslLine(dslDocument.ranges, destinationView === 'baseline' ? mappings : effectiveMappings, line), 'dsl')
  }

  const coverageChips: Array<{ key: string; label: string; value: number; tooltip: string }> = [
    { key: 'converted', label: 'Converted mappings', value: coverage.converted, tooltip: COVERAGE_TOOLTIPS.converted },
    { key: 'preserved', label: 'Preserved mappings', value: coverage.preserved, tooltip: COVERAGE_TOOLTIPS.preserved },
    { key: 'review', label: 'Needs review', value: coverage.review, tooltip: COVERAGE_TOOLTIPS.review },
    { key: 'unsupported', label: 'Unsupported', value: coverage.unsupported, tooltip: COVERAGE_TOOLTIPS.unsupported },
  ]

  const sourceWrapDisabled = Boolean(selectedFile && !noOriginTarget && !shouldWrapScriptJsonLines(sourceText))
  const dslWrapDisabled = Boolean(!sourceOnly && dslDocument && destinationPath && dslActiveRange && !shouldWrapScriptJsonLines(dslDocument.text))
  const wrapDisabledBySize = sourceWrapDisabled || dslWrapDisabled
  const effectiveWrapLines = !wrapDisabledBySize && wrapLines

  return (
    <section ref={reviewRootRef} id={id} className={`source-map-review${sourceOnly ? ' source-map-original-only' : ''}`} aria-label={sourceOnly ? 'Original import source review' : undefined}>
      <div className={`source-map-header ${showTitle ? '' : 'title-hidden'}`}>
        {showTitle && (
          <ImportReviewSectionHeader title={title} description={sourceOnly ? 'Inspect captured source and original import paths. Native transformations can change action positions.' : 'Compare source and draft code. Select either side to highlight the corresponding mapping.'} />
        )}
        <div className="source-map-header-controls">
          <div className="source-map-coverage" role="group" aria-label={sourceOnly ? 'Original import conversion coverage' : 'Conversion coverage'}>
            {coverageChips.map(chip => {
              const category = chip.key as MappingCategory
              const active = categoryFilter === category
              return (
                <TooltipButton
                  key={chip.key}
                  type="button"
                  className={`source-map-status source-map-status-filter ${CATEGORY_CLASS[chip.key]}${active ? ' active' : ''}`}
                  title={chip.tooltip}
                  aria-pressed={active}
                  disabled={chip.value === 0}
                  onClick={() => toggleCategoryFilter(category)}
                >
                  {chip.label}: {chip.value}
                </TooltipButton>
              )
            })}
            {dslDocument && (
              <TooltipButton type="button" disabled={identity.checking} aria-expanded={showNoOrigin} onClick={() => setShowNoOrigin(value => !value)}
                className={`source-map-status ${coverage.dslWithoutOrigin > 0 ? 'unsupported' : 'converted'}`}
                title={COVERAGE_TOOLTIPS.dslWithoutOrigin}
              >
                DSL without source origin: {identity.checking ? 'Verifying…' : coverage.dslWithoutOrigin}
              </TooltipButton>
            )}
          </div>
          {onToggleWorkspaceMaximized && (
            <div className="source-map-header-actions">
              <TooltipButton
                type="button"
                className="btn btn-sm btn-ghost source-map-workspace-toggle"
                aria-pressed={workspaceMaximized}
                title={workspaceMaximized ? 'Restore side panels' : 'Expand source mapping workspace'}
                onClick={onToggleWorkspaceMaximized}
              >
                {workspaceMaximized ? 'Restore workspace' : 'Expand workspace'}
              </TooltipButton>
            </div>
          )}
        </div>
      </div>

      {sourceOnly && <p role="note">These mappings describe the original import before native transformations. Source navigation and conversion coverage refer to that captured import.</p>}

      {(omittedFiles.length > 0 || previewOnlyFiles.length > 0 || unaccountedFiles > 0 || isBoundedJavaPreview) && (
        <aside className="source-map-incomplete" role="note" aria-label="Source preview limits">
          <strong>Preview limits only — not an import issue</strong>
          <p>Preview limits do not truncate the imported script or remove data from the import. Any conversion issues are reported separately.</p>
          {unaccountedFiles > 0 && (
            <p className="source-map-preview-integrity" role="alert">{unaccountedFiles} source file{unaccountedFiles === 1 ? ' is' : 's are'} not accounted for by the review payload. Review file counts are inconsistent; re-import before approval.</p>
          )}
          {isBoundedJavaPreview && (
            <p className="source-map-preview-integrity" role={javaSourceManifest ? undefined : 'alert'}>
              {javaSourceManifest
                ? 'Approval is bound to the immutable full Java source manifest. Content outside this preview requires out-of-band review of the governed original archive before approval.'
                : 'The immutable full Java source manifest is missing; re-import before approval.'}
            </p>
          )}
          {(omittedFiles.length > 0 || previewOnlyFiles.length > 0) && (
            <details className="source-map-preview-files">
              <summary>View files with limited previews ({omittedFiles.length + previewOnlyFiles.length})</summary>
              <ul aria-label="Files with limited previews">
                {previewOnlyFiles.map(file => (
                  <li key={file.path}>
                    <code className="source-map-preview-path">{file.path}</code>
                    <span className="source-map-preview-status">Shortened in preview</span>
                    <button className="btn btn-sm btn-secondary" type="button" aria-label={`View preview of ${file.path}`} onClick={() => selectSourceFile(file.path)}>View preview</button>
                  </li>
                ))}
                {omittedFiles.map(path => (
                  <li key={path}>
                    <code className="source-map-preview-path">{path}</code>
                    <span className="source-map-preview-status">Not shown in preview</span>
                    <span className="source-map-preview-original">See original archive</span>
                  </li>
                ))}
              </ul>
            </details>
          )}
        </aside>
      )}

      {isJavaVuserReview && javaSourceManifest && (
        <div className="source-map-manifest" aria-label="Java full-source manifest">
          <strong>Full-source manifest</strong>
          <span>{javaSourceManifest.file_count} Java file{javaSourceManifest.file_count === 1 ? '' : 's'}</span>
          <span>{javaSourceManifest.total_bytes.toLocaleString()} bytes</span>
          <code title={javaSourceManifest.digest}>{javaSourceManifest.digest}</code>
        </div>
      )}

      <div className="source-map-toolbar import-review-toolbar" data-help-topic="import.source_mapping">
        <button
          type="button"
          className="btn btn-sm btn-ghost source-map-toggle-mappings"
          style={{ border: '1px solid var(--border)' }}
          aria-expanded={!isTableCollapsed}
          aria-controls="source-mapping-table-region"
          onClick={() => setIsTableCollapsed(prev => !prev)}
        >
          {isTableCollapsed ? `Show mappings (${filteredMappings.length})` : 'Hide mappings'}
        </button>
        <label className="source-map-compact-field">
          <span>Captured source file ({files.length})</span>
          <select value={selectedFile?.path || ''} onChange={event => selectSourceFile(event.target.value)}>
            {!selectedFile && <option value="">No unambiguous source file</option>}
            {sourceFileOptions.map(file => (
              <option key={file.path} value={file.path}>
                {file.path}{file.truncated && !file.full_sha256 ? ' (truncated)' : ''}
              </option>
            ))}
          </select>
        </label>
        <label className="source-map-compact-field">
          <span>Filter Mappings</span>
          <input value={filter} onChange={event => { setFilter(event.target.value); setIsTableCollapsed(false) }} placeholder="Function, target, status…" />
        </label>
        {(filter || categoryFilter !== '') && <button type="button" className="btn btn-sm btn-ghost" onClick={() => { setFilter(''); setCategoryFilter('') }}>Clear filters</button>}
        <CodeLineWrapToggle
          disabled={wrapDisabledBySize}
          wrapLines={effectiveWrapLines}
          onChange={setWrapLines}
        />
        <button
          type="button"
          className="btn btn-sm btn-secondary source-map-view-options-trigger"
          aria-haspopup="dialog"
          aria-expanded={showViewOptions}
          onClick={() => setShowViewOptions(true)}
        >
          View options &amp; export
        </button>
        {showViewOptions && (
          <SourceMapPopupDialog
            title="View options & export"
            className="source-map-view-options"
            onClose={() => setShowViewOptions(false)}
          >
            <div className="source-map-review-controls import-review-toolbar">
              <label>{sourceOnly ? 'Source scope' : 'Comparison scope'}<select value={contextOnly ? 'context' : 'full'} onChange={event => { setContextOnly(event.target.value === 'context'); setLastSelectionOrigin(null); setSourceRevealRequestId(value => value + 1); setDestinationRevealRequestId(value => value + 1) }}><option value="context">Mapped context</option><option value="full">Full document</option></select></label>
              {!sourceOnly && <label>Destination version<select value={destinationView} onChange={event => { setDestinationView(event.target.value as typeof destinationView); setNoOriginTarget(''); if (noOriginTarget) onSelectMapping?.(selectedMapping); setDestinationRevealRequestId(value => value + 1) }}><option value="current">Current draft</option><option value="baseline" disabled={!identity.state?.snapshot}>Review baseline</option></select></label>}
              <button
                type="button"
                className="btn btn-sm btn-secondary"
                onClick={() => { void exportCsv() }}
              >
                Export filtered mappings
              </button>
              <div className="source-map-shortcuts-note">
                <strong>Keyboard shortcuts</strong>
                <p>In the mapping list, use ↑/↓ and Home/End to select. Use [ and ] to move between unacknowledged review items while focus is in this workspace.</p>
              </div>
            </div>
          </SourceMapPopupDialog>
        )}
        <nav className="lr-mapping-navigation" aria-label="Review mapping navigation">
          {[-1, 1].map(direction => <button key={direction} type="button" className="btn btn-secondary btn-sm" disabled={!mappings.some(m => ['review', 'review_only', 'unsupported', 'blocked', 'external_required'].includes(m.status))} onClick={() => { const reviewItems = mappings.filter(m => ['review', 'review_only', 'unsupported', 'blocked', 'external_required'].includes(m.status)); const index = reviewItems.findIndex(m => m.id === selectedMappingId); selectMapping(reviewItems[index < 0 ? direction < 0 ? reviewItems.length - 1 : 0 : (index + direction + reviewItems.length) % reviewItems.length]) }}>{direction < 0 ? 'Previous review mapping' : 'Next review mapping'}</button>)}
          <button type="button" className="btn btn-sm btn-secondary source-map-status-help" aria-haspopup="dialog" aria-expanded={showStatusHelp} onClick={() => setShowStatusHelp(true)}>About review status</button>
          {showStatusHelp && <SourceMapPopupDialog title="About review status" className="source-map-status-help-dialog" onClose={() => setShowStatusHelp(false)}><p>{sourceOnly ? 'Conversion coverage describes original import mappings. It does not establish native replay or current draft readiness.' : 'Conversion coverage describes source mappings, not import issues or execution readiness. Not reviewed means no acknowledgement has been recorded. Review acknowledgement does not resolve blockers.'}</p></SourceMapPopupDialog>}
        </nav>
        {!sourceOnly && selectedMapping && !noOriginTarget && (
          <MappingReviewDetails
            key={selectedMapping.id + (identity.state?.decisions[selectedMapping.id]?.reviewedAt || '') + (identity.resolved[selectedMapping.id]?.path || '')}
            mapping={selectedMapping}
            script={script}
            state={identity.state}
            resolution={identity.resolved[selectedMapping.id]}
            checking={identity.checking}
            sectionLabel={targetSectionLabel(destinationPath)}
            wholeConfig={isWholeConfigMapping(selectedMapping)}
            statusLabelText={formatStatusLabel(selectedMapping.status)}
            supportModeLabelText={formatSupportModeLabel(selectedMapping.support_mode) || 'Not specified'}
            sourceRangeText={formatSourceRange(selectedMapping)}
            onChange={onChangeReview}
            dirty={draftDirty}
          />
        )}
        {!sourceOnly && onRepairTarget && selectedMapping && !noOriginTarget && selectedMapping.target_path && (!repairPaths || repairPaths.includes(selectedMapping.target_path)) && <button type="button" className="btn btn-primary btn-sm" onClick={() => onRepairTarget(selectedMapping.target_path!)}>Review related import issue</button>}
      </div>
      {!sourceOnly && destinationView === 'baseline' && <p>Review baseline captured {identity.state?.capturedAt ? formatDateTime(identity.state.capturedAt, { seconds: true }) : 'when this script was opened'}. This is a review reference, not a verified original import snapshot.</p>}
      {identity.error && <p role="alert">{identity.error}</p>}

      {!sourceOnly && showNoOrigin && !identity.checking && <div className="source-map-origin-list" aria-label="Destination items without source origin">{dslStatus.withoutOrigin.length ? dslStatus.withoutOrigin.map(path => <button className="btn btn-sm btn-ghost" type="button" key={path} onClick={() => { setNoOriginTarget(path); onSelectMapping?.(null); setDestinationRevealRequestId(value => value + 1) }}>{path}</button>) : <p>Every tracked destination item has a source mapping.</p>}</div>}
      <div className={`source-map-workspace ${isTableCollapsed ? '' : 'with-navigator'}`}>
      <div id="source-mapping-table-region" ref={tableWrapRef} className="source-map-table-wrap" data-table-pagination="off" role="region" aria-label="Source mapping table keyboard navigation" tabIndex={0} onKeyDownCapture={handleTableKeyDown} style={{ display: isTableCollapsed ? 'none' : 'block' }}>
        <table className="source-map-table" aria-label="Source conversion mappings">
          <colgroup>
            <col className="source-map-col-source" />
            <col className="source-map-col-function" />
            <col className="source-map-col-target" />
            <col className="source-map-col-status" />
          </colgroup>
          <thead>
            <tr>
              <th scope="col" aria-sort={sortField === 'source' ? sortDirection === 'asc' ? 'ascending' : 'descending' : 'none'}><button type="button" onClick={() => handleSort('source')}>Source</button></th>
              <th scope="col" aria-sort={sortField === 'function' ? sortDirection === 'asc' ? 'ascending' : 'descending' : 'none'}><button type="button" onClick={() => handleSort('function')}>Function</button></th>
              <th scope="col" aria-sort={sortField === 'target' ? sortDirection === 'asc' ? 'ascending' : 'descending' : 'none'}><button type="button" onClick={() => handleSort('target')}>{sourceOnly ? 'Original import path' : 'Imported target'}</button></th>
              <th scope="col" aria-sort={sortField === 'status' ? sortDirection === 'asc' ? 'ascending' : 'descending' : 'none'}><button type="button" onClick={() => handleSort('status')}>Status</button></th>
            </tr>
          </thead>
          <tbody>
            {virtualizeRows && virtualPaddingTop > 0 && (
              <tr aria-hidden="true" className="source-map-virtual-spacer">
              <td colSpan={4} aria-hidden="true" style={{ height: virtualPaddingTop, padding: 0, border: 0 }} />
              </tr>
            )}
            {mappingRowsToRender.map(({ mapping, virtualItem }) => (
              <tr
                key={mapping.id}
                data-index={virtualItem ? virtualItem.index : undefined}
                ref={node => { rowRefs.current[mapping.id] = node; if (virtualItem) rowVirtualizer.measureElement(node) }}
                className={mapping.id === selectedMapping?.id ? 'active' : ''}
                data-mapping-id={mapping.id}
                data-target-path={mapping.target_path || ''}
              >
                <td className="cell-mono source-map-source-cell" title={formatSourceRange(mapping)}><button type="button" data-mapping-select aria-current={mapping.id === selectedMappingId ? 'true' : undefined} tabIndex={mapping.id === selectedMappingId ? 0 : -1} onClick={() => selectMapping(mapping)}>{formatSourceRange(mapping)}</button></td>
                <td className="source-map-function-cell" title={mapping.function || '-'}>{mapping.function || '-'}</td>
                <td className="cell-mono source-map-target-cell" title={mappingTargetLabel(mapping)}>{mappingTargetLabel(mapping)}{identity.resolved[mapping.id]?.status === 'moved' && <small>Current: {identity.resolved[mapping.id].path}</small>}{['changed', 'missing', 'ambiguous'].includes(identity.resolved[mapping.id]?.status) && <small>Identity: {identity.resolved[mapping.id].status}</small>}</td>
                <td className="source-map-status-cell">
                  <div className="source-map-status-stack">
                    <span className={`source-map-status ${CATEGORY_CLASS[statusCategory(mapping.status)]}`}>
                      {formatStatusLabel(mapping.status)}
                    </span>
                    {mapping.support_mode && (
                      <span className={`source-map-support-mode ${supportModeClass(mapping.support_mode)}`.trim()}>
                        {formatSupportModeLabel(mapping.support_mode)}
                      </span>
                    )}
                    {!sourceOnly && <span>{identity.state?.decisions[mapping.id] ? acknowledgedMappingIds.has(mapping.id) ? 'Acknowledged' : 'Review decision recorded — inspect details' : 'Not reviewed'}</span>}
                  </div>
                </td>
              </tr>
            ))}
            {virtualizeRows && virtualPaddingBottom > 0 && (
              <tr aria-hidden="true" className="source-map-virtual-spacer">
              <td colSpan={4} aria-hidden="true" style={{ height: virtualPaddingBottom, padding: 0, border: 0 }} />
              </tr>
            )}
            {filteredMappings.length === 0 && (
              <tr>
                <td colSpan={4} className="source-map-empty">No source mappings match this filter.</td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      <div className="source-map-comparison">
      {unmappedIssueFocus && <p className="source-map-issue-focus" role="status">No direct source mapping was identified for “{unmappedIssueFocus.title}”. {unmappedIssueFocus.filePath ? `Showing ${unmappedIssueFocus.filePath}${unmappedIssueFocus.line ? `:${unmappedIssueFocus.line}` : ''} for inspection.` : 'Select a captured source file to inspect this finding.'}</p>}
      {sourceOnly && selectedMapping && !noOriginTarget && (
        <div className="source-map-selected-details">
          <strong>{selectedMapping.function || formatSourceRange(selectedMapping)}</strong>
          <span>Original conversion: {formatStatusLabel(selectedMapping.status)} · Original support mode: {formatSupportModeLabel(selectedMapping.support_mode) || 'Not specified'}</span>
          <span>Original import path: <code>{selectedMapping.target_path || (isWholeConfigMapping(selectedMapping) ? 'script configuration' : 'Unavailable')}</code></span>
          {selectedMapping.notes && <p>{selectedMapping.notes}</p>}
        </div>
      )}
      {selectedMapping && !noOriginTarget && !filteredMappings.some(mapping => mapping.id === selectedMapping.id) && <p role="status">The selected mapping is outside the current filters. Clear filters to reveal it in the list.</p>}
      {exportError && <div className="scenario-script-status error" role="alert">{exportError}</div>}

      <div ref={codePanelsRef} className="source-map-panels">
        <div className={`source-map-panel ${maximizedPane === 'dsl' ? 'hidden' : maximizedPane === 'source' ? 'maximized' : ''}`}>
          <div className="source-map-panel-header">
            <strong title={selectedFile?.path}>Original source · {selectedFile?.path || 'Unavailable'}</strong>
            <div style={{ display: 'flex', gap: '8px' }}>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => void copyValue('source-excerpt', sourceExcerpt)} disabled={!copySupported || !sourceExcerpt}>
                {copied === 'source-excerpt' ? 'Copied' : 'Copy mapped source'}
              </button>
              <button
                type="button"
                className="btn btn-sm btn-ghost"
                disabled={!copySupported || !selectedFile}
                title={selectedFile?.truncated && fullText.status !== 'ready' ? retainedPreviewCopyTitle(selectedFile, fullText, Boolean(projectId)) : undefined}
                onClick={() => void copyValue('source-full', fullText.status === 'ready' ? sourceText : withoutPreviewMarker(sourceText, selectedFile?.truncated))}
              >
                {copied === 'source-full'
                  ? 'Copied'
                  : selectedFile?.truncated && fullText.status !== 'ready'
                    ? 'Copy retained source preview'
                    : 'Copy whole source file'}
              </button>
              {!sourceOnly && <button type="button" className="btn btn-sm btn-ghost" onClick={() => setMaximizedPane(maximizedPane === 'source' ? null : 'source')}>
                {maximizedPane === 'source' ? 'Return to comparison' : 'Expand source'}
              </button>}
            </div>
          </div>
          {selectedFile && !noOriginTarget && sourceTextNote && <p className="source-map-text-limit" role="status">{sourceTextNote}</p>}
          {selectedFile && !noOriginTarget ? (
            <LazyLoadBoundary title="The source code comparison pane could not be loaded.">
              <Suspense fallback={<PaneFallback />}>
                <LinkedCodePane
                  value={sourceText}
                  language={selectedFile.language}
                  searchQuery={filter}
                  gutterStatuses={sourceGutter}
                  activeRange={sourceActiveRange}
                  onLineClick={handleSourceLineClick}
                  ariaLabel={`${selectedFile.path} source`}
                  maxHeight="100%"
                  wrapLines={effectiveWrapLines}
                  contextLines={contextOnly ? 4 : undefined}
                  revealMode="request"
                  revealRequestId={sourceRevealRequestId}
                  revealOnMount
                />
              </Suspense>
            </LazyLoadBoundary>
          ) : (
            <div className="source-map-empty">{noOriginTarget ? 'This destination item has no source mapping.' : 'No source file content was captured.'}</div>
          )}
        </div>

        {!sourceOnly && <div className={`source-map-panel ${maximizedPane === 'source' ? 'hidden' : maximizedPane === 'dsl' ? 'maximized' : ''}`}>
          <div className="source-map-panel-header">
            <strong title={destinationPath}>Destination · {destinationView === 'baseline' ? 'Review baseline' : 'Current draft'} · {destinationPath || 'No verified mapping'}</strong>
            <div style={{ display: 'flex', gap: '8px' }}>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => void copyValue('dsl-excerpt', dslExcerpt)} disabled={!copySupported || !dslExcerpt}>
                {copied === 'dsl-excerpt' ? 'Copied' : 'Copy mapped destination'}
              </button>
              <button type="button" className="btn btn-sm btn-ghost" disabled={!copySupported || !dslDocument} onClick={() => void copyValue('dsl-full', dslDocument?.text || '')}>
                {copied === 'dsl-full' ? 'Copied' : 'Copy whole destination'}
              </button>
              <button type="button" className="btn btn-sm btn-ghost" onClick={() => setMaximizedPane(maximizedPane === 'dsl' ? null : 'dsl')}>
                {maximizedPane === 'dsl' ? 'Return to comparison' : 'Expand destination'}
              </button>
            </div>
          </div>
          {dslDocument && destinationPath && dslActiveRange ? (
            <LazyLoadBoundary title="The generated DSL comparison pane could not be loaded.">
              <Suspense fallback={<PaneFallback />}>
                <LinkedCodePane
                  value={dslDocument.text}
                  language="json"
                  semanticMode="apex-dsl"
                  searchQuery={filter}
                  gutterStatuses={dslStatus.lines}
                  activeRange={dslActiveRange}
                  onLineClick={handleDslLineClick}
                  ariaLabel="Generated DSL"
                  maxHeight="100%"
                  wrapLines={effectiveWrapLines}
                  contextLines={contextOnly ? 4 : undefined}
                  revealMode="request"
                  revealRequestId={destinationRevealRequestId}
                  revealOnMount
                />
              </Suspense>
            </LazyLoadBoundary>
          ) : (
            <div className="source-map-empty">{!dslDocument ? 'Destination is not available yet.' : identity.checking ? 'Verifying mapping identity…' : !selectedMapping ? unmappedIssueFocus ? 'No destination mapping is linked to this finding. Other mappings for this source file are listed above.' : 'This captured file has no destination mappings. Select a mapped file or inspect destination items without source origin.' : !selectedMapping.target_path && !identity.resolved[selectedMapping.id]?.path && isWholeConfigMapping(selectedMapping) ? 'This source element shaped the script configuration as a whole rather than one field, so there is no single destination to highlight. Its notes say where its values went.' : !selectedMapping.target_path && !identity.resolved[selectedMapping.id]?.path ? 'This source construct has no mapped destination. Its conversion status and review notes explain what needs attention.' : 'No verified destination. Inspect mapping details to re-link an edited, removed, or ambiguous target.'}</div>
          )}
        </div>}
      </div>
      </div>
      </div>
    </section>
  )
}
