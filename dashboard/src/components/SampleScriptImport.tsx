import { ImportConversionDetails } from './ImportConversionDetails'
import { useUnsavedWorkGuard } from '../hooks/NavigationGuardProvider'
import { useHasTopbarContributionProvider } from '../hooks/TopbarContributionProvider'
import { importSourceName } from '../appTopbar'
import ImportWorkflowGuide from './ImportWorkflowGuide'
import ImportSaveConfirmation from './ImportSaveConfirmation'
import { importScenarioName, useImportScenario } from './useImportScenario'
import { useImportSaveOutcome, type ImportSaveDestination } from './useImportSaveOutcome'
import { useCallback, useEffect, useId, useMemo, useReducer, useRef, useState, type CSSProperties } from 'react'
import { useAsyncTask } from '../hooks/useAsyncTask'
import { useApi } from '../hooks/useApi'
import {
  describeMergedFiles,
  formatFileLabel,
  mergePrimarySamples,
  mergeSecondarySamples,
  sampleAcceptForFormat,
  supportsMultiPrimary,
  supportsMultiSecondary,
  type LoadedSample,
  type SampleFormat,
} from './sampleImportUtils'
import { type SampleImportResult, type SecretBindingSelection, type SharedValues } from '../types/scriptImports'
import { type StoredScript } from '../types'
import { type ReplayPreflight, type ScriptDataSource, type ScriptDefinition, type SourceReview } from '../types/scripts'
import { getErrorMessage } from '../utils/errorUtils'
import { isDesktopSurface } from '../desktop/desktopBridge'
import { canUseNativeDialogs, filesFromDroppedPaths, nativeFileReadErrorMessage, pickFilesViaBridge, shouldUseBrowserFileFallback } from '../desktop/desktopFiles'
import { useDesktopFileDrop } from '../desktop/useDesktopFileDrop'
import DropIngestOverlay from './DropIngestOverlay'
import { describeAccepted, describeReading, useDropIngestFeedback } from './dropIngestFeedback'
import { createJavaHttpDraft } from './scriptDraftFactories'
import { attachImportCorrelationSuggestions, createReplaySessionId } from './scriptEditorUtils'
import ScriptImportReview from './ScriptImportReview'
import ImportFileAssets from './ImportFileAssets'
import { fileAssetSources, importAssetID } from './importFileAssetUtils'
import { useImportSaveChoices } from './importReimport'
import { type SecretBindingReviewHandle } from './SecretBindingReview'
import SourceMappingReview from './SourceMappingReview'
import ReplayPreflightCard from './ReplayPreflightCard'
import { buildLocalReplayPreflight } from './replayPreflightUtils'
import { withFallbackPersistedScript } from './importSaveUtils'
import { useImportReviewGeneration } from './importReviewGeneration'
import { refreshedSecretBindingRequirements } from './secretBindingUtils'
import { credentialPreservingImportDraftRequiresSave, earliestImportDraftExpiry } from './protectedImportSession'
import { type ImportedSaveResult } from './useScriptsAuthoringState'
import MillisecondsInput, { DurationHint } from './MillisecondsInput'
import {
  type ImportCoverageData,
  useImportReviewRailHost,
  usePublishImportCoverage,
} from './importRightRailState'
import { useSourceSecretSessionLifecycle } from './sourceSecretSessionLifecycle'
import { HTTPVersionModeField } from './HTTPVersionModeField'
import type { HTTPVersionImportMode } from './httpVersionModel'
import './SampleScriptImport.css'
import { countLabel } from '../utils/numberFormat'
import { validateImportFilesTotalSize, validateUtf8PayloadByteSize } from '../utils/importSizeLimits'
import { useSuggestImportFolderName } from './importDestinationContext'

type AuthType = 'none' | 'basic' | 'bearer'
type PacingType = 'none' | 'fixed_delay'
type SampleImportPreset = 'default' | 'java-http'

type SampleImportOptions = {
  name: string
  base_url: string
  include_assertions: boolean
  infer_extractors: boolean
  include_static_assets: boolean
  http_version_mode: HTTPVersionImportMode
  auth_type: AuthType
  auth_username: string
  auth_password: string
  auth_token: string
  think_time_ms: string
  pacing_type: PacingType
  pacing_delay_ms: string
  continue_on_error: boolean
  max_retries: string
  request_timeout_ms: string
  user_agent: string
  default_headers: string
}

type SampleImportOptionsState = {
  values: SampleImportOptions
  touched: Partial<Record<keyof SampleImportOptions, boolean>>
}

type SampleImportOptionsAction =
  | { type: 'update'; field: keyof SampleImportOptions; value: SampleImportOptions[keyof SampleImportOptions] }
  | { type: 'reset' }

interface Props {
  initialFiles?: File[] | null
  projectId?: string
  // Destination folder for saved scripts; see ProtocolAssetImport.
  folderId?: string | null
  onImported?: (result: ImportedSaveResult) => void
  onEdit?: (script: ScriptDefinition) => void
  onRegisterDraftSave?: (handler: ((saved: StoredScript) => void) | null) => void
  onClose?: () => void
  preset?: SampleImportPreset
  onOperationBusyChange?: (busy: boolean) => void
}

const formatHelp: Record<SampleFormat, string> = {
  raw_http: 'Paste a raw HTTP request and an optional sample response. Include a Host header or provide a base URL override.',
  curl: 'Paste a curl command. The importer derives method, URL, headers, and body automatically.',
  rest_json: 'Paste structured JSON with request/response objects or a requests array.',
  har: 'Paste a HAR file or a single HAR entry JSON object.',
}

const sampleTemplates: Record<SampleFormat, { primary: string; secondary?: string }> = {
  raw_http: {
    primary: 'POST /v1/login HTTP/1.1\nHost: api.example.com\nContent-Type: application/json\n\n{"username":"demo","password":"secret"}',
    secondary: 'HTTP/1.1 200 OK\nContent-Type: application/json\n\n{"token":"session-token-123","userId":91234}',
  },
  curl: {
    primary: `curl -X POST https://api.example.com/v1/orders \\
  -H 'Content-Type: application/json' \\
  -H 'Authorization: Bearer my-token' \\
  -d '{"item":"widget","qty":5}'`,
  },
  rest_json: {
    primary: `{
  "requests": [
    {
      "request": {
        "method": "POST",
        "url": "https://api.example.com/v1/session",
        "headers": {"Content-Type": "application/json"},
        "body": {"username": "demo", "password": "secret"}
      },
      "response": {
        "status": 201,
        "body": {"sessionId": "session-12345"}
      }
    }
  ]
}`,
  },
  har: {
    primary: `{
  "log": {
    "entries": [
      {
        "request": {
          "method": "GET",
          "url": "https://api.example.com/v1/orders",
          "headers": [{"name": "Accept", "value": "application/json"}]
        },
        "response": {
          "status": 200,
          "content": {"text": "{"orders":[]}"}
        }
      }
    ]
  }
}`,
  },
}

const javaHttpTemplates: Partial<Record<SampleFormat, { primary: string; secondary?: string }>> = {
  raw_http: {
    primary: 'POST /java/session HTTP/1.1\nHost: api.example.com\nContent-Type: application/x-java-serialized-object\nAccept: application/x-java-serialized-object\n\nrO0ABXQABGRlbW8=',
    secondary: 'HTTP/1.1 200 OK\nContent-Type: application/x-java-serialized-object\n\nrO0ABXQACnNlc3Npb24=',
  },
  curl: {
    primary: `curl -X POST https://api.example.com/java/session \\
  -H 'Content-Type: application/x-java-serialized-object' \\
  -H 'Accept: application/x-java-serialized-object' \\
  --data 'rO0ABXQABGRlbW8='`,
  },
  har: {
    primary: `{
  "log": {
    "entries": [
      {
        "request": {
          "method": "POST",
          "url": "https://api.example.com/java/session",
          "headers": [
            {"name": "Content-Type", "value": "application/x-java-serialized-object"},
            {"name": "Accept", "value": "application/x-java-serialized-object"}
          ],
          "postData": {"text": "rO0ABXQABGRlbW8="}
        },
        "response": {
          "status": 200,
          "content": {"text": "rO0ABXQACnNlc3Npb24="}
        }
      }
    ]
  }
}`,
  },
}

const defaultFormatByPreset: Record<SampleImportPreset, SampleFormat> = {
  default: 'rest_json',
  'java-http': 'raw_http',
}

const availableFormatsByPreset: Record<SampleImportPreset, SampleFormat[]> = {
  default: ['rest_json', 'raw_http', 'curl', 'har'],
  'java-http': ['raw_http', 'curl', 'har'],
}

const javaHttpDefaults = createJavaHttpDraft().config.java_http || {}

function getSampleTemplate(preset: SampleImportPreset, format: SampleFormat) {
  if (preset === 'java-http' && javaHttpTemplates[format]) {
    return javaHttpTemplates[format]!
  }
  return sampleTemplates[format]
}

function getFormatHelp(preset: SampleImportPreset, format: SampleFormat): string {
  if (preset === 'java-http') {
    if (format === 'raw_http') {
      return 'Paste a raw HTTP request whose body is already a base64-encoded serialized Java payload. Optional sample responses should also preserve the opaque base64 body.'
    }
    if (format === 'curl') {
      return 'Paste a curl command whose --data body is already a base64-encoded serialized Java payload.'
    }
    if (format === 'har') {
      return 'Paste a HAR captured from a Java-RPC-over-HTTP client. Request/response bodies should already be base64-encoded serialized Java payloads.'
    }
  }
  return formatHelp[format]
}

function looksLikeBase64(value: string): boolean {
  const trimmed = value.trim()
  if (!trimmed) return true
  return trimmed.length % 4 === 0 && /^[A-Za-z0-9+/=\r\n]+$/.test(trimmed)
}

// A Java serialized object stream begins with the magic bytes 0xAC 0xED 0x00 0x05,
// which always base64-encode to a leading "rO0AB" prefix regardless of the payload
// that follows. Checking the prefix avoids decoding while still validating the codec.
function looksLikeJavaSerialized(value: string): boolean {
  return value.replace(/[\r\n]/g, '').trim().startsWith('rO0AB')
}

function promoteScriptToJavaHTTP(script: ScriptDefinition): ScriptDefinition {
  return {
    ...script,
    protocol: 'java_http',
    config: {
      ...script.config,
      java_http: {
        ...javaHttpDefaults,
        ...(script.config?.java_http || {}),
      },
    },
  }
}

function appendJavaHTTPWarnings(script: ScriptDefinition, warnings: string[]): string[] {
  const nextWarnings = [...warnings]
  const nonEmptyBodies = script.actions
    .map(action => (typeof action.body === 'string' ? action.body : ''))
    .filter(body => {
      const trimmed = body.trim()
      return trimmed !== '' && !/^\{\{file\.[^}]+\}\}$/.test(trimmed)
    })
  const hasNonBase64Body = nonEmptyBodies.some(body => !looksLikeBase64(body))
  // A body can be valid base64 yet not be a Java serialized object — flag that
  // separately so the user can verify the codec/source rather than silently
  // shipping a payload the java_http protocol can't meaningfully replay.
  const hasNonJavaSerializedBody = nonEmptyBodies.some(body => looksLikeBase64(body) && !looksLikeJavaSerialized(body))

  const warning = hasNonBase64Body
    ? 'One or more imported request bodies are not base64-encoded. Java-over-HTTP replay expects opaque base64-encoded serialized bytes, so review those actions before saving.'
    : 'Java-over-HTTP imports assume request and response payloads are already base64-encoded serialized Java bytes. Review the generated draft before saving.'
  if (!nextWarnings.includes(warning)) {
    nextWarnings.push(warning)
  }
  if (hasNonJavaSerializedBody) {
    const magicWarning = 'One or more base64 bodies do not decode to a Java serialized object stream (expected magic bytes 0xAC 0xED 0x00 0x05). Verify the codec or source before saving.'
    if (!nextWarnings.includes(magicWarning)) {
      nextWarnings.push(magicWarning)
    }
  }
  return nextWarnings
}

function sourceReviewForSample(result?: SampleImportResult | null, script?: ScriptDefinition | null): SourceReview | null {
  const metadataReview = script?.metadata?.import?.preserved?.source_review as SourceReview | undefined
  const review = result?.source_review || metadataReview
  if (!review || (!Array.isArray(review.source_files) && !Array.isArray(review.mappings))) return null
  return review
}

function isFileAssetEmpty(source: ScriptDataSource): boolean {
  return !(source.storage_ref?.trim() || source.path?.trim() || source.inline_data?.trim())
}

function attachReplayPreflight(script: ScriptDefinition, preflight: ReplayPreflight): ScriptDefinition {
  return {
    ...script,
    metadata: {
      ...(script.metadata || {}),
      import: {
        ...(script.metadata?.import || {}),
        preserved: {
          ...(script.metadata?.import?.preserved || {}),
          replay_preflight: preflight,
        },
      },
    },
  }
}

function replaceImportResultScript(result: SampleImportResult, script: ScriptDefinition, preflight: ReplayPreflight): SampleImportResult {
  const scripts = result.scripts?.length
    ? result.scripts.map((entry, index) => (index === 0 || entry.name === script.name ? script : entry))
    : [script]
  return {
    ...result,
    script,
    scripts,
    preflight,
  }
}

const initialOptions: SampleImportOptions = {
  name: '',
  base_url: '',
  include_assertions: true,
  infer_extractors: true,
  include_static_assets: false,
  http_version_mode: 'upgrade',
  auth_type: 'none',
  auth_username: '',
  auth_password: '',
  auth_token: '',
  think_time_ms: '1000',
  pacing_type: 'none',
  pacing_delay_ms: '0',
  continue_on_error: true,
  max_retries: '0',
  request_timeout_ms: '60000',
  user_agent: '',
  default_headers: '',
}

const initialOptionsState: SampleImportOptionsState = {
  values: initialOptions,
  touched: {},
}

function sampleImportOptionsReducer(state: SampleImportOptionsState, action: SampleImportOptionsAction): SampleImportOptionsState {
  switch (action.type) {
    case 'update':
      return {
        values: {
          ...state.values,
          [action.field]: action.value,
        },
        touched: {
          ...state.touched,
          [action.field]: true,
        },
      }
    case 'reset':
      return initialOptionsState
    default:
      return state
  }
}

// The first non-blank line names most pasted samples; used to pick the format
// instead of parsing raw HTTP or cURL as JSON.
function sniffSampleFormat(text: string): SampleFormat | null {
  const trimmed = text.trimStart()
  const firstLine = trimmed.split(/\r?\n/, 1)[0]?.trim() || ''
  if (/^curl\s/i.test(firstLine)) return 'curl'
  if (/^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+\S+(\s+HTTP\/\d(\.\d)?)?$/.test(firstLine)) return 'raw_http'
  if (trimmed.startsWith('{') && /"log"\s*:/.test(trimmed) && /"entries"\s*:/.test(trimmed)) return 'har'
  if (trimmed.startsWith('{') || trimmed.startsWith('[')) return 'rest_json'
  return null
}

const SAMPLE_FORMAT_LABELS: Record<SampleFormat, string> = { rest_json: 'REST JSON', raw_http: 'Raw HTTP', curl: 'cURL', har: 'HAR / HAR Entry' }

function inferSampleFormatFromFile(file: File | undefined, fallback: SampleFormat): SampleFormat {
  const name = file?.name.toLowerCase() || ''
  if (name.endsWith('.curl') || name.endsWith('.sh')) return 'curl'
  if (name.endsWith('.har')) return 'har'
  if (name.endsWith('.http') || name.endsWith('.req') || name.endsWith('.request')) return 'raw_http'
  return fallback
}

export default function SampleScriptImport({ initialFiles, projectId, folderId, onImported, onEdit, onRegisterDraftSave, onClose, preset: initialPreset = 'default', onOperationBusyChange }: Props) {
  const api = useApi()
  const hasTopbar = useHasTopbarContributionProvider()
  const importScenario = useImportScenario(projectId)
  const sourceSecretSessions = useSourceSecretSessionLifecycle(api.discardImportSecretSession)
  const primaryFileRef = useRef<HTMLInputElement>(null)
  const secondaryFileRef = useRef<HTMLInputElement>(null)
  const primaryDropRef = useRef<HTMLDivElement>(null)
  const secondaryDropRef = useRef<HTMLDivElement>(null)
  const [preset, setPreset] = useState<SampleImportPreset>(initialPreset)
  const defaultFormat = defaultFormatByPreset[initialPreset]
  const defaultTemplate = getSampleTemplate(initialPreset, defaultFormat)
  const [format, setFormat] = useState<SampleFormat>(defaultFormat)
  const [primaryContent, setPrimaryContent] = useState(defaultTemplate.primary)
  const [secondaryContent, setSecondaryContent] = useState(defaultTemplate.secondary || '')
  const [primaryFileName, setPrimaryFileName] = useState('')
  useSuggestImportFolderName(primaryFileName)
  const [secondaryFileName, setSecondaryFileName] = useState('')
  const [primaryFileNames, setPrimaryFileNames] = useState<string[]>([])
  const [secondaryFileNames, setSecondaryFileNames] = useState<string[]>([])
  const [primaryMergedCount, setPrimaryMergedCount] = useState(0)
  const [secondaryMergedCount, setSecondaryMergedCount] = useState(0)
  const [dragTarget, setDragTarget] = useState<'primary' | 'secondary' | null>(null)
  // One drop animation per sample field. Destructured callbacks stay stable so
  // the native drop handlers keep their identity for useDesktopFileDrop.
  const primaryIngest = useDropIngestFeedback()
  const secondaryIngest = useDropIngestFeedback()
  const { begin: beginPrimaryIngest, succeed: succeedPrimaryIngest, fail: failPrimaryIngest } = primaryIngest
  const { begin: beginSecondaryIngest, succeed: succeedSecondaryIngest, fail: failSecondaryIngest } = secondaryIngest
  const primaryLabelId = useId()
  const primaryTextareaId = useId()
  const secondaryLabelId = useId()
  const secondaryTextareaId = useId()
  const [messageError, setMessageError] = useState('')
  const [formatNotice, setFormatNotice] = useState('')
  const [optionsStale, setOptionsStale] = useState(false)
  const convertTask = useAsyncTask<SampleImportResult>()
  const saveTask = useAsyncTask<StoredScript>()
  const [{ values: options, touched: touchedOptions }, dispatchOptions] = useReducer(sampleImportOptionsReducer, initialOptionsState)
  const [pendingAssetUploads, setPendingAssetUploads] = useState(0)
  const assetSessionRef = useRef(0)
  const fileReadSeqRef = useRef(0)
  const inFlightUploadContextRef = useRef<{ session: number; projectId?: string } | null>(null)
  const credentialReviewRef = useRef<SecretBindingReviewHandle | null>(null)
  const [settingsEditing, setSettingsEditing] = useState(false)
  const [internalReviewBusy, setInternalReviewBusy] = useState(false)
  const desktop = isDesktopSurface()
  const [browserPickerFallback, setBrowserPickerFallback] = useState(false)
  const nativeDialogs = desktop && canUseNativeDialogs() && !browserPickerFallback

  const result = convertTask.value
  const latestResultRef = useRef<SampleImportResult | null>(result)
  latestResultRef.current = result
  const genericBatchSaveOperationRef = useRef<{
    result: SampleImportResult
    projectId?: string
    folderId: string | null
    updateKey: string
    operationId: string
  } | null>(null)
  const {
    generation: reviewGeneration,
    generationRef: reviewGenerationRef,
    advance: advanceReviewGeneration,
  } = useImportReviewGeneration()
  const reviewScope = `${reviewGeneration}:${projectId || ''}`
  const { savedResult, publish: publishSaved, openSaved, recordSaved } = useImportSaveOutcome(reviewScope, onImported)
  const onRegisterDraftSaveRef = useRef(onRegisterDraftSave)
  onRegisterDraftSaveRef.current = onRegisterDraftSave
  useEffect(() => {
    const register = onRegisterDraftSaveRef.current
    if (!register) return
    register(saved => recordSaved(saved))
    return () => register(null)
  }, [recordSaved])
  useUnsavedWorkGuard('SampleScriptImport', 'Sample import review', Boolean(result) && !savedResult, () => undefined)
  const reviewProjectIdRef = useRef(projectId)
  reviewProjectIdRef.current = projectId
  const latestSampleInputsRef = useRef({
    primaryContent,
    secondaryContent,
    options,
  })
  latestSampleInputsRef.current = {
    primaryContent,
    secondaryContent,
    options,
  }
  const buildImportSampleRequestBody = useCallback((
    contentText: string,
    responseText: string,
    fmt: SampleFormat,
    opts: SampleImportOptions,
    projId?: string,
  ) => ({
    name: opts.name || undefined,
    project_id: projId,
    format: fmt,
    content: contentText,
    response_content: responseText || undefined,
    options: {
      base_url: opts.base_url || undefined,
      include_assertions: opts.include_assertions,
      infer_extractors: opts.infer_extractors,
      include_static_assets: fmt === 'har' ? opts.include_static_assets : undefined,
      http_version_mode: fmt === 'har' ? opts.http_version_mode : undefined,
    },
  }), [])
  const resetConvertTask = convertTask.reset
  const resetSaveTask = saveTask.reset
  const invalidateSampleSource = useCallback(() => {
    fileReadSeqRef.current += 1
    sourceSecretSessions.clear('conversion')
    const generation = advanceReviewGeneration()
    assetSessionRef.current += 1
    inFlightUploadContextRef.current = null
    resetConvertTask()
    resetSaveTask()
    setOptionsStale(false)
    setMessageError('')
    setPendingAssetUploads(0)
    return generation
  }, [advanceReviewGeneration, resetConvertTask, resetSaveTask, sourceSecretSessions])
  useEffect(() => () => {
    // Route transitions can unmount this importer without invoking Back.
    // Fence any persistence response so it refreshes the library without
    // navigating over whichever authoring surface replaced this review.
    reviewGenerationRef.current += 1
  }, [reviewGenerationRef])
  const updateOption = <K extends keyof SampleImportOptions>(field: K, value: SampleImportOptions[K]) => {
    if (result !== null) {
      setOptionsStale(true)
    } else {
      invalidateSampleSource()
    }
    dispatchOptions({ type: 'update', field, value })
  }
  const previousProjectIdRef = useRef(projectId)
  useEffect(() => {
    if (previousProjectIdRef.current === projectId) return
    previousProjectIdRef.current = projectId
    invalidateSampleSource()
  }, [invalidateSampleSource, projectId])
  const error = messageError || convertTask.error || saveTask.error
  const converting = convertTask.pending
  const saving = saveTask.pending
  const operationBusy = converting || saving || internalReviewBusy || pendingAssetUploads > 0
  useEffect(() => {
    onOperationBusyChange?.(operationBusy)
    return () => onOperationBusyChange?.(false)
  }, [onOperationBusyChange, operationBusy])
  const availableFormats = availableFormatsByPreset[preset]
  const isJavaHttpPreset = preset === 'java-http'
  const reviewedScript = result?.script || result?.scripts?.[0] || null
  const saveChoices = useImportSaveChoices(result?.existing_scripts)
  const sourceReview = sourceReviewForSample(result, reviewedScript)
  const importFileAssets = fileAssetSources(reviewedScript)
  const hasMissingFileAssets = importFileAssets.some(isFileAssetEmpty)
  const replayPreflight = reviewedScript ? (result?.preflight || buildLocalReplayPreflight(reviewedScript)) : null
  const editRequiresCredentialPreservingSave = credentialPreservingImportDraftRequiresSave(
    result,
    reviewedScript,
    result?.secret_binding_requirements,
  )

  const handleFormatChange = (nextFormat: SampleFormat) => {
    invalidateSampleSource()
    const template = getSampleTemplate(preset, nextFormat)
    setFormat(nextFormat)
    setPrimaryContent(template.primary)
    setSecondaryContent(template.secondary || '')
    setPrimaryFileName('')
    setSecondaryFileName('')
    setPrimaryFileNames([])
    setSecondaryFileNames([])
    setPrimaryMergedCount(0)
    setSecondaryMergedCount(0)
  }

  const handlePresetChange = (nextPreset: SampleImportPreset) => {
    invalidateSampleSource()
    const nextFormat = defaultFormatByPreset[nextPreset]
    const template = getSampleTemplate(nextPreset, nextFormat)
    setPreset(nextPreset)
    setFormat(nextFormat)
    setPrimaryContent(template.primary)
    setSecondaryContent(template.secondary || '')
    setPrimaryFileName('')
    setSecondaryFileName('')
    setPrimaryFileNames([])
    setSecondaryFileNames([])
    setPrimaryMergedCount(0)
    setSecondaryMergedCount(0)
  }

  // Resolves with what happened, so drop handlers can settle the drop animation.
  // 'superseded' means a newer load took over and now owns the animation.
  const handleFilesLoad = useCallback(async (files: File[], target: 'primary' | 'secondary', formatOverride?: SampleFormat): Promise<'loaded' | 'superseded' | 'error'> => {
    const loadSeq = ++fileReadSeqRef.current
    const initialGeneration = reviewGenerationRef.current
    const sourceProjectId = reviewProjectIdRef.current
    const readIsCurrent = () => fileReadSeqRef.current === loadSeq && reviewGenerationRef.current === initialGeneration && reviewProjectIdRef.current === sourceProjectId

    const sizeCheck = validateImportFilesTotalSize('sample', files, target === 'primary' ? 'Sample files' : 'Response sample files')
    if (!sizeCheck.ok) {
      setMessageError(sizeCheck.message)
      return 'error'
    }
    const {
      primaryContent: currentPrimary,
      secondaryContent: currentSecondary,
      options: currentOptions,
    } = latestSampleInputsRef.current
    const otherSlotBytes = new TextEncoder().encode(target === 'primary' ? currentSecondary : currentPrimary).byteLength
    const incomingFilesBytes = files.reduce((sum, file) => sum + (file.size || 0), 0)
    const combinedRawCheck = validateUtf8PayloadByteSize('sample', otherSlotBytes + incomingFilesBytes, 'Sample and response inputs')
    if (!combinedRawCheck.ok) {
      setMessageError(combinedRawCheck.message)
      return 'error'
    }
    const effectiveFormat = formatOverride || format
    try {
      const loaded = await Promise.all(files.map(async (file) => ({ file, text: await file.text() })))
      if (!readIsCurrent()) return 'superseded'
      const normalized: LoadedSample[] = loaded.map(item => ({ name: item.file.name, text: item.text }))
      if (target === 'primary') {
        const merged = mergePrimarySamples(effectiveFormat, normalized)
        const payloadBytes = new TextEncoder().encode(JSON.stringify(buildImportSampleRequestBody(
          merged.content,
          latestSampleInputsRef.current.secondaryContent,
          effectiveFormat,
          currentOptions,
          sourceProjectId,
        ))).byteLength
        const payloadCheck = validateUtf8PayloadByteSize('sample', payloadBytes, 'Sample request payload')
        if (!payloadCheck.ok) {
          setMessageError(payloadCheck.message)
          return 'error'
        }
        invalidateSampleSource()
        const names = normalized.map(item => item.name)
        setPrimaryContent(merged.content)
        setPrimaryFileName(formatFileLabel(names))
        setPrimaryFileNames(names)
        setPrimaryMergedCount(merged.mergedCount)
      } else {
        const merged = mergeSecondarySamples(effectiveFormat, normalized)
        const payloadBytes = new TextEncoder().encode(JSON.stringify(buildImportSampleRequestBody(
          latestSampleInputsRef.current.primaryContent,
          merged.content,
          effectiveFormat,
          currentOptions,
          sourceProjectId,
        ))).byteLength
        const payloadCheck = validateUtf8PayloadByteSize('sample', payloadBytes, 'Sample request payload')
        if (!payloadCheck.ok) {
          setMessageError(payloadCheck.message)
          return 'error'
        }
        invalidateSampleSource()
        const names = normalized.map(item => item.name)
        setSecondaryContent(merged.content)
        setSecondaryFileName(formatFileLabel(names))
        setSecondaryFileNames(names)
        setSecondaryMergedCount(merged.mergedCount)
      }
      setMessageError('')
      return 'loaded'
    } catch (error: unknown) {
      if (!readIsCurrent()) return 'superseded'
      setMessageError(getErrorMessage(error, `Failed to read ${files[0]?.name || 'sample file'}`))
      return 'error'
    }
  }, [buildImportSampleRequestBody, format, invalidateSampleSource, reviewGenerationRef])

  // Load a set of externally-dropped files exactly ONCE, when that set changes —
  // not on every format/preset change. initialFiles is held in authoring state
  // for the whole import session, so depending on `format`/`handleFilesLoad`
  // (which itself depends on format) re-ran this effect on every user format
  // change, re-loading the dropped file over the user's edits and snapping the
  // Format dropdown back to the file's inferred format.
  const processedInitialFilesRef = useRef<typeof initialFiles | null>(null)
  useEffect(() => {
    if (!initialFiles || initialFiles.length === 0) return
    if (processedInitialFilesRef.current === initialFiles) return
    processedInitialFilesRef.current = initialFiles
    const nextFormat = inferSampleFormatFromFile(initialFiles[0], format)
    if (nextFormat !== format) {
      setFormat(nextFormat)
    }
    void handleFilesLoad(supportsMultiPrimary(nextFormat) ? initialFiles : [initialFiles[0]], 'primary', nextFormat)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initialFiles])

  const handleDragOver = (event: React.DragEvent, target: 'primary' | 'secondary') => {
    event.preventDefault()
    if (event.dataTransfer.types.includes('Files')) {
      setDragTarget(target)
      event.dataTransfer.dropEffect = 'copy'
    }
  }

  const handleDragLeave = (event: React.DragEvent, target: 'primary' | 'secondary') => {
    event.preventDefault()
    if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return
    if (dragTarget === target) {
      setDragTarget(null)
    }
  }

  // Drop feedback is per field, so route to the matching animation.
  const ingestFor = useCallback((target: 'primary' | 'secondary') => (
    target === 'primary'
      ? { begin: beginPrimaryIngest, succeed: succeedPrimaryIngest, fail: failPrimaryIngest }
      : { begin: beginSecondaryIngest, succeed: succeedSecondaryIngest, fail: failSecondaryIngest }
  ), [beginPrimaryIngest, succeedPrimaryIngest, failPrimaryIngest, beginSecondaryIngest, succeedSecondaryIngest, failSecondaryIngest])

  // Only the newest drop per field owns that field's animation. A load can be
  // superseded by an unrelated invalidation (typing in the textarea, changing
  // format/options) as well as by a newer drop, so the sequence — not the
  // 'superseded' outcome — decides who is allowed to settle the spinner.
  const ingestSeqRef = useRef({ primary: 0, secondary: 0 })

  const beginIngest = useCallback((target: 'primary' | 'secondary', count: number) => {
    const seq = ingestSeqRef.current[target] + 1
    ingestSeqRef.current[target] = seq
    ingestFor(target).begin(describeReading(count))
    return seq
  }, [ingestFor])

  const settleIngest = useCallback((target: 'primary' | 'secondary', seq: number, outcome: 'loaded' | 'superseded' | 'error', count: number) => {
    // A newer drop on this field is already animating — leave it alone.
    if (ingestSeqRef.current[target] !== seq) return
    const ingest = ingestFor(target)
    // 'superseded' here means the content never landed, so it must clear rather
    // than confirm — otherwise the spinner runs until the watchdog fires.
    if (outcome === 'loaded') ingest.succeed(describeAccepted(count))
    else ingest.fail()
  }, [ingestFor])

  const handleDrop = (event: React.DragEvent, target: 'primary' | 'secondary') => {
    event.preventDefault()
    setDragTarget(null)
    if (desktop) return
    const files = Array.from(event.dataTransfer.files || [])
    if (files.length > 0) {
      const allowMultiple = target === 'primary' ? supportsMultiPrimary(format) : supportsMultiSecondary(format)
      const selected = allowMultiple ? files : [files[0]]
      const seq = beginIngest(target, selected.length)
      void handleFilesLoad(selected, target).then(outcome => settleIngest(target, seq, outcome, selected.length))
    }
  }

  const handleNativeSamplePaths = useCallback((paths: string[], target: 'primary' | 'secondary') => {
    const seq = beginIngest(target, paths.length)
    void filesFromDroppedPaths(paths).then(files => {
      setDragTarget(null)
      if (files.length === 0) {
        settleIngest(target, seq, 'error', 0)
        return
      }
      const allowMultiple = target === 'primary' ? supportsMultiPrimary(format) : supportsMultiSecondary(format)
      const selected = allowMultiple ? files : [files[0]]
      void handleFilesLoad(selected, target).then(outcome => settleIngest(target, seq, outcome, selected.length))
    }).catch(error => {
      setDragTarget(null)
      settleIngest(target, seq, 'error', 0)
      setMessageError(nativeFileReadErrorMessage(error))
      if (shouldUseBrowserFileFallback(error)) setBrowserPickerFallback(true)
    })
  }, [format, handleFilesLoad, beginIngest, settleIngest])
  const handleNativePrimaryPaths = useCallback((paths: string[]) => handleNativeSamplePaths(paths, 'primary'), [handleNativeSamplePaths])
  const handleNativeSecondaryPaths = useCallback((paths: string[]) => handleNativeSamplePaths(paths, 'secondary'), [handleNativeSamplePaths])
  useDesktopFileDrop(primaryDropRef, handleNativePrimaryPaths, desktop)
  useDesktopFileDrop(secondaryDropRef, handleNativeSecondaryPaths, desktop)

  const handleBrowseSample = useCallback((target: 'primary' | 'secondary') => {
    const accept = target === 'primary' ? sampleAcceptForFormat(format) : '.txt,.json,.http,.log'
    const multiple = target === 'primary' ? supportsMultiPrimary(format) : supportsMultiSecondary(format)
    if (nativeDialogs) {
      void pickFilesViaBridge(accept, multiple).then(files => {
        if (files.length > 0) {
          void handleFilesLoad(multiple ? files : [files[0]], target)
        }
      }).catch(error => {
        setMessageError(nativeFileReadErrorMessage(error))
        if (shouldUseBrowserFileFallback(error)) {
          setBrowserPickerFallback(true)
          if (target === 'primary') primaryFileRef.current?.click()
          else secondaryFileRef.current?.click()
        }
      })
      return
    }
    if (target === 'primary') {
      primaryFileRef.current?.click()
    } else {
      secondaryFileRef.current?.click()
    }
  }, [format, handleFilesLoad, nativeDialogs])

  const buildScriptWithOptions = (baseScript?: ScriptDefinition) => {
    const script = JSON.parse(JSON.stringify(baseScript || {})) as ScriptDefinition
    script.name = options.name.trim() || script.name
    script.config = script.config || {}
    script.config.base_url = options.base_url.trim() || script.config.base_url || ''
    if (touchedOptions.think_time_ms || !script.config.think_time) {
      const parsedThinkTime = options.think_time_ms.trim() !== '' && Number.isFinite(Number(options.think_time_ms))
        ? Math.max(0, Number(options.think_time_ms))
        : 1000
      script.config.think_time = {
        type: 'fixed',
        mean_ms: parsedThinkTime,
      }
    }
    if (touchedOptions.pacing_type || touchedOptions.pacing_delay_ms || !script.config.pacing) {
      script.config.pacing = options.pacing_type === 'fixed_delay'
        ? { type: 'fixed_delay', delay_ms: Number(options.pacing_delay_ms) || 0 }
        : { type: 'none' }
    }
    script.config.error_handling = {
      ...(script.config.error_handling || {}),
      ...(touchedOptions.continue_on_error ? { continue_on_error: options.continue_on_error } : {}),
      ...(touchedOptions.max_retries || script.config.error_handling?.max_retries === undefined
        ? { max_retries: Number(options.max_retries) || 0 }
        : {}),
    }
    script.config.http = {
      ...(script.config.http || {}),
      ...(touchedOptions.request_timeout_ms || script.config.http?.request_timeout_ms === undefined
        ? { request_timeout_ms: parseRequestTimeoutMs(options.request_timeout_ms) ?? 60000 }
        : {}),
    }
    if (options.user_agent.trim()) {
      script.config.http.user_agent = options.user_agent.trim()
    }

    const parsedHeaders = parseDefaultHeaders(options.default_headers)
    if (parsedHeaders && parsedHeaders !== true) {
      script.config.http.default_headers = mergeDefaultHeaders(script.config.http.default_headers, parsedHeaders)
    }

    if (options.auth_type === 'basic') {
      script.config.http.auth = {
        type: 'basic',
        username: options.auth_username.trim(),
        password: options.auth_password.trim(),
      }
    } else if (options.auth_type === 'bearer') {
      script.config.http.auth = {
        type: 'bearer',
        token: options.auth_token.trim(),
      }
    }

    return script
  }

  const handleConvert = async () => {
    if (!primaryContent.trim()) {
      setMessageError('Provide sample input before converting.')
      return
    }
    const headersValid = parseDefaultHeaders(options.default_headers, true)
    if (headersValid === false) {
      setMessageError('Default headers must be a valid JSON object.')
      return
    }
    if (touchedOptions.request_timeout_ms && options.request_timeout_ms.trim() !== '' && parseRequestTimeoutMs(options.request_timeout_ms) === undefined) {
      setMessageError('Request timeout must be a whole number of milliseconds greater than 0.')
      return
    }
    const payload = buildImportSampleRequestBody(primaryContent, secondaryContent, format, options, reviewProjectIdRef.current)
    const payloadCheck = validateUtf8PayloadByteSize('sample', new TextEncoder().encode(JSON.stringify(payload)).byteLength, 'Sample request payload')
    if (!payloadCheck.ok) {
      setMessageError(payloadCheck.message)
      return
    }

    const sourceGeneration = advanceReviewGeneration()
    const sourceProjectId = reviewProjectIdRef.current
    const requestIsCurrent = () => reviewGenerationRef.current === sourceGeneration
      && reviewProjectIdRef.current === sourceProjectId
    setOptionsStale(false)
    setMessageError('')
    resetSaveTask()
    try {
      await convertTask.run(
        async () => {
          const res = await api.importSample({ ...payload, project_id: sourceProjectId })

          if (!requestIsCurrent()) {
            sourceSecretSessions.discardUnaccepted(sourceProjectId, res.source_secret_session_id)
            throw new Error('The sample source changed while conversion was running. Review the current input and try again.')
          }
          sourceSecretSessions.replace('conversion', sourceProjectId, res.source_secret_session_id)

          const builtScript = buildScriptWithOptions(res.script)
          const finalScript = isJavaHttpPreset ? promoteScriptToJavaHTTP(builtScript) : builtScript
          const correlatedScript = attachImportCorrelationSuggestions(finalScript, 'sample-import', res.correlations)
          const warnings = isJavaHttpPreset ? appendJavaHTTPWarnings(finalScript, res.warnings) : res.warnings

          return {
            ...res,
            script: correlatedScript,
            warnings,
          }
        },
        { clearValue: true },
      )
      if (requestIsCurrent()) setPendingAssetUploads(0)
    } catch (error: unknown) {
      if (requestIsCurrent()) {
        const message = getErrorMessage(error, 'Sample conversion failed')
        // Parser output is for engineers; say what to change instead.
        setMessageError(/failed to parse JSON sample/i.test(message)
          ? `This sample is not valid JSON for the ${SAMPLE_FORMAT_LABELS[format]} format. Choose the Sample format that matches what you pasted, or fix the JSON.`
          : message)
      }
    }
  }

  const handleSave = async (destination: ImportSaveDestination = 'stay') => {
    if (savedResult) return
    // Each dataset whose data pool link must be chosen again, as the save answered.
    let saveWarnings: string[] = []
    const publish = (result: ImportedSaveResult) => publishSaved(saveWarnings.length > 0 ? { ...result, warnings: saveWarnings } : result, destination)
    const sourceGeneration = reviewGenerationRef.current
    const sourceProjectId = reviewProjectIdRef.current
    const sourceResult = latestResultRef.current
    const scriptToSave = latestResultRef.current?.script ?? latestResultRef.current?.scripts?.[0]
    if (!scriptToSave) return
    if (fileAssetSources(scriptToSave).some(isFileAssetEmpty)) {
      setMessageError('Upload every imported file asset before saving this script.')
      return
    }
    const requestIsCurrent = () => reviewGenerationRef.current === sourceGeneration
      && reviewProjectIdRef.current === sourceProjectId
      && latestResultRef.current === sourceResult
    setMessageError('')
    try {
      const savedScript = await saveTask.run(async () => {
        const destinationFolderId = scriptToSave.folder_id ?? folderId ?? null
        // An update keeps the earlier script; a choice changed since the last
        // attempt is a different save, so it takes a new operation.
        const updateTargets = saveChoices.updateTargets(1)
        const updateKey = JSON.stringify(updateTargets ?? null)
        const retained = genericBatchSaveOperationRef.current
        const operationId = retained
          && retained.result === sourceResult
          && retained.projectId === sourceProjectId
          && retained.folderId === destinationFolderId
          && retained.updateKey === updateKey
          ? retained.operationId
          : `sample-import-${createReplaySessionId()}`
        genericBatchSaveOperationRef.current = {
          result: sourceResult!,
          projectId: sourceProjectId,
          folderId: destinationFolderId,
          updateKey,
          operationId,
        }
        const response = await api.commitGenericImportBatch({
          scripts: [scriptToSave],
          folder_id: destinationFolderId,
          operation_id: operationId,
          source_profile: 'sample',
          ...(updateTargets ? { update_targets: updateTargets } : {}),
        })
        saveWarnings = response.warnings || []
        if (response.count !== 1 || response.scripts.length !== 1) {
          throw new Error('The atomic sample import save did not return the stored script. Retry the same save to reconcile its result.')
        }
        if (genericBatchSaveOperationRef.current?.operationId === operationId) {
          genericBatchSaveOperationRef.current = null
        }
        return response.scripts[0]
      })
      publish({
        scripts: [withFallbackPersistedScript(savedScript, scriptToSave)],
        ...(!requestIsCurrent() ? { stayInImportReview: true } : {}),
      })
    } catch (error: unknown) {
      if (requestIsCurrent()) setMessageError(getErrorMessage(error, 'Failed to save generated script'))
    }
  }

  const handleEdit = () => {
    const currentResult = latestResultRef.current
    const currentScript = currentResult?.script ?? currentResult?.scripts?.[0]
    if (!currentScript) return
    if (credentialPreservingImportDraftRequiresSave(
      currentResult,
      currentScript,
      currentResult?.secret_binding_requirements,
    )) {
      if (!onImported) {
        setMessageError('Save this credential-preserving import before opening it in the Visual Editor.')
        return
      }
      void handleSave('editor')
      return
    }
    onEdit?.(currentScript)
  }

  const handleParameterizationApplied = (
    parameterizedScript: ScriptDefinition,
    _diffs: unknown[],
    _selectedIds: string[],
    importDraftExpiresAt?: string,
    refreshedRequirements?: SampleImportResult['secret_binding_requirements'],
    serverPreflight?: ReplayPreflight,
  ) => {
    if (!result) return
    advanceReviewGeneration()
    resetSaveTask()
    // A settings apply returns the server's re-evaluated preflight (project
    // secrets included); other edits rebuild the local one.
    const preflight = serverPreflight ?? buildLocalReplayPreflight(parameterizedScript)
    convertTask.setValue({
      ...replaceImportResultScript(result, attachReplayPreflight(parameterizedScript, preflight), preflight),
      ...(refreshedRequirements ? { secret_binding_requirements: refreshedRequirements } : {}),
      import_draft_expires_at: importDraftExpiresAt,
    })
  }

  const handleSharedValuesApplied = (
    updatedScripts: ScriptDefinition[],
    _diffs: unknown[],
    refreshed?: SharedValues,
    importDraftExpiresAt?: (string | null)[],
  ) => {
    if (!result || updatedScripts.length === 0) return
    advanceReviewGeneration()
    resetSaveTask()
    const preflight = buildLocalReplayPreflight(updatedScripts[0])
    const scripts = updatedScripts.map((script, index) => (
      index === 0 ? attachReplayPreflight(script, preflight) : script
    ))
    const rotatedExpiry = earliestImportDraftExpiry(importDraftExpiresAt)
    const nextResult: SampleImportResult = {
      ...result,
      script: scripts[0],
      scripts,
      preflight,
      ...(refreshed ? { shared_values: refreshed } : {}),
      ...(rotatedExpiry ? { import_draft_expires_at: rotatedExpiry } : {}),
    }
    latestResultRef.current = nextResult
    convertTask.setValue(nextResult)
  }

  const handleSecretBindingsApply = async (bindings: SecretBindingSelection[]) => {
    if (!result || !reviewedScript) return
    const sourceGeneration = reviewGenerationRef.current
    const sourceProjectId = reviewProjectIdRef.current
    const requestIsCurrent = () => reviewGenerationRef.current === sourceGeneration && reviewProjectIdRef.current === sourceProjectId
    try {
      const resolved = await api.applySecretBindings({ script: reviewedScript, bindings })
      if (!requestIsCurrent()) throw new Error('The import result changed while credentials were being prepared. Review the current draft and try again.')
      const preflight = buildLocalReplayPreflight(resolved.script)
      const nextResult = {
        ...replaceImportResultScript(result, attachReplayPreflight(resolved.script, preflight), preflight),
        secret_binding_requirements: resolved.secret_binding_requirements,
        import_draft_expires_at: resolved.import_draft_expires_at,
      }
      latestResultRef.current = nextResult
      convertTask.setValue(nextResult)
    } catch (error: unknown) {
      if (!requestIsCurrent()) throw error
      const refreshed = refreshedSecretBindingRequirements(error)
      if (refreshed) convertTask.setValue({ ...result, secret_binding_requirements: refreshed })
      throw error
    }
  }

  const handleAssetUploaded = (mergedScript: ScriptDefinition, sourceSession: number, sourceProjectId?: string) => {
    const currentResult = latestResultRef.current
    if (!currentResult || assetSessionRef.current !== sourceSession || reviewProjectIdRef.current !== sourceProjectId) return
    advanceReviewGeneration()
    const preflight = buildLocalReplayPreflight(mergedScript)
    const scriptWithPreflight = attachReplayPreflight(mergedScript, preflight)
    const nextResult = replaceImportResultScript(currentResult, scriptWithPreflight, preflight)
    latestResultRef.current = nextResult
    convertTask.setValue(nextResult)
  }

  const railHost = useImportReviewRailHost()
  const offloadToRail = railHost.hosted
  const sampleCoverage = useMemo<ImportCoverageData>(() => (
    isJavaHttpPreset
      ? {
          subtitle: 'Bounded Java-over-HTTP sample conversion',
          supportedProtocols: ['Java over HTTP (java_http)'],
          sections: [
            {
              key: 'supported',
              tone: 'success',
              title: 'Supported inputs',
              unitSingular: 'format',
              unitPlural: 'formats',
              preview: 'Raw HTTP, cURL with base64 Java payloads',
              items: [
                { id: 'raw-http', label: 'Raw HTTP request samples', detail: 'Base64-encoded serialized Java payload bodies' },
                { id: 'curl', label: 'cURL commands', detail: 'Promoted to java_http protocol actions' },
              ],
            },
            {
              key: 'review',
              tone: 'warning',
              title: 'Review required',
              unitSingular: 'limit',
              unitPlural: 'limits',
              preview: 'Opaque binary decoding and auth bindings',
              items: [
                { id: 'codec', label: 'Serialized Java object mutation', detail: 'Bounded codec inspection; dynamic class loading requires the external Java runner' },
              ],
            },
          ],
        }
      : {
          subtitle: 'Request sample conversion into HTTP or SOAP drafts',
          supportedProtocols: ['HTTP / REST', 'SOAP (auto-promoted when consistently SOAP)'],
          sections: [
            {
              key: 'supported',
              tone: 'success',
              title: 'Supported sample formats',
              unitSingular: 'format',
              unitPlural: 'formats',
              preview: 'Raw HTTP, cURL, REST JSON, HAR snippets',
              items: [
                { id: 'raw', label: 'Raw HTTP & cURL', detail: 'Headers, query params, bodies, and optional response correlation' },
                { id: 'rest-har', label: 'REST JSON & HAR entries', detail: 'Sequential HTTP actions, inferred assertions, and extractors' },
              ],
            },
          ],
        }
  ), [isJavaHttpPreset])
  usePublishImportCoverage(sampleCoverage)

  const conversionDetailsFacts = result ? [
    { label: 'Actions', value: result.stats.converted_actions },
    { label: 'Assertions', value: result.stats.assertions },
    { label: 'Extractors', value: result.stats.extractors },
    { label: 'Correlations', value: result.stats.correlations_detected },
    ...(typeof result.stats.filtered_assets === 'number' && result.stats.filtered_assets > 0 ? [{ label: 'Filtered assets', value: result.stats.filtered_assets }] : []),
  ] : []

  return (
    <div className="sample-import">
      <ImportSaveConfirmation
        recentName={savedResult?.scripts.length ? importScenarioName(primaryFileName, savedResult.scripts) : undefined}
        result={savedResult}
        onImportMore={() => { importScenario.reset(); handleBrowseSample('primary') }}
        onOpen={openSaved}
        disabled={operationBusy}
        onCreateScenario={importScenario.available && savedResult?.scripts.length
          ? () => void importScenario.create(importScenarioName(primaryFileName, savedResult.scripts), savedResult.scripts)
          : undefined}
        scenarioBusy={importScenario.busy}
        scenarioError={savedResult ? importScenario.errorFor(savedResult.scripts) : ''}
      />
      <div className="sample-import-header">
        <div>
          <h2 className={hasTopbar ? 'sr-only' : undefined}>{isJavaHttpPreset ? 'Import Java over HTTP samples' : importSourceName('sample')}</h2>
          {(!offloadToRail || !result) && (
            <p className="sample-import-subtitle">
              {isJavaHttpPreset
                ? 'Create a Java-over-HTTP draft from raw HTTP or cURL samples that already preserve base64-encoded serialized Java payloads.'
                : 'Create an APEX Load script from raw HTTP, curl, REST JSON, or HAR data, then layer in runtime details before saving.'}
            </p>
          )}
        </div>
        {onClose && <button type="button" className="btn btn-secondary" disabled={settingsEditing} onClick={() => {
          invalidateSampleSource()
          onClose()
        }}>Back</button>}
      </div>

      {(!offloadToRail || !result) && (
        <ImportWorkflowGuide stage={savedResult ? 'saved' : result ? 'review' : 'source'} />
      )}

      <details className="import-source-setup" open={!result}>
        <summary>Source & conversion options — changing these requires a new review</summary>
      <fieldset disabled={settingsEditing} className="import-source-fields">
      <div className="sample-import-card">
        <div className="sample-import-section-header">
          <div>
            <h3>1. Input format</h3>
            <p>{getFormatHelp(preset, format)}</p>
          </div>
          <div className="sample-import-format-controls">
            <select aria-label="Sample format" value={format} onChange={e => { setFormatNotice(''); handleFormatChange(e.target.value as SampleFormat) }}>
              {availableFormats.map((option) => (
                <option key={option} value={option}>
                  {SAMPLE_FORMAT_LABELS[option]}
                </option>
              ))}
            </select>
            {formatNotice && <span className="sample-import-format-notice" role="status">{formatNotice}</span>}
            <select aria-label="Payload profile" value={preset} onChange={e => handlePresetChange(e.target.value as SampleImportPreset)}>
              <option value="default">Standard API</option>
              <option value="java-http">Java over HTTP</option>
            </select>
          </div>
        </div>

        <div className="settings-notice">
          {isJavaHttpPreset
            ? 'Java-over-HTTP imports are intentionally bounded to raw HTTP and cURL samples whose opaque request bodies are already base64-encoded serialized Java bytes. The generated draft is promoted to the `java_http` protocol for review in the editor.'
            : 'SOAP-shaped raw HTTP, curl, REST JSON, and HAR request samples can now be promoted into SOAP scripts when the imported sample set is consistently SOAP-oriented. Mixed sample sets still stay on the HTTP protocol surface.'}
        </div>

        <div className="sample-import-grid two-col">
          <div
            data-help-topic="import.sample_format"
            ref={primaryDropRef}
            role="group"
            aria-labelledby={primaryLabelId}
            className={`sample-import-field sample-import-span-2 ${dragTarget === 'primary' ? 'sample-import-drop-active' : ''}`}
            style={desktop ? ({ '--wails-drop-target': 'drop' } as CSSProperties) : undefined}
            onDragOver={event => handleDragOver(event, 'primary')}
            onDragLeave={event => handleDragLeave(event, 'primary')}
            onDrop={event => handleDrop(event, 'primary')}
          >
            <label id={primaryLabelId} htmlFor={primaryTextareaId}>
              <span>Primary sample</span>
            </label>
            <div className={`sample-import-upload-row ${primaryIngest.hostClassName}`}>
              <DropIngestOverlay phase={primaryIngest.phase} label={primaryIngest.label} inline />
              <input
                ref={primaryFileRef}
                type="file"
                accept={sampleAcceptForFormat(format)}
                multiple={supportsMultiPrimary(format)}
                hidden
                onChange={e => {
                  const files = Array.from(e.target.files || [])
                  if (files.length > 0) handleFilesLoad(files, 'primary')
                  e.target.value = ''
                }}
              />
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => handleBrowseSample('primary')}>
                {supportsMultiPrimary(format) ? 'Upload Sample Files' : 'Upload Sample File'}
              </button>
              <span className="sample-import-drop-hint">{supportsMultiPrimary(format) ? 'or drag files here' : 'or drag a file here'}</span>
              {primaryFileName && <span className="sample-import-file-name">{primaryFileName}</span>}
            </div>
            {primaryFileNames.length > 0 && (
              <div className="sample-import-upload-summary">
                <p>{describeMergedFiles(format, 'primary', primaryFileNames, primaryMergedCount)}</p>
                <div className="sample-import-file-list">
                  {primaryFileNames.map((name) => <span key={name} className="sample-import-file-chip">{name}</span>)}
                </div>
              </div>
            )}
            <textarea id={primaryTextareaId} aria-label="Primary sample" value={primaryContent} onChange={e => {
              invalidateSampleSource()
              const next = e.target.value
              setPrimaryContent(next)
              // Follow what was pasted when it is plainly another supported format.
              const detected = sniffSampleFormat(next)
              // A single HAR entry is a JSON object too; only a full HAR file moves away from it.
              const ambiguousJson = detected === 'rest_json' && format === 'har'
              if (detected && !ambiguousJson && detected !== format && availableFormats.includes(detected)) {
                setFormat(detected)
                setFormatNotice(`This looks like ${SAMPLE_FORMAT_LABELS[detected]}; Sample format switched to match.`)
              }
            }} rows={format === 'curl' ? 8 : 14} spellCheck={false} />
          </div>

          {(format === 'raw_http' || format === 'curl') && (
            <div
              ref={secondaryDropRef}
              role="group"
              aria-labelledby={secondaryLabelId}
              className={`sample-import-field sample-import-span-2 ${dragTarget === 'secondary' ? 'sample-import-drop-active' : ''}`}
              style={desktop ? ({ '--wails-drop-target': 'drop' } as CSSProperties) : undefined}
              onDragOver={event => handleDragOver(event, 'secondary')}
              onDragLeave={event => handleDragLeave(event, 'secondary')}
              onDrop={event => handleDrop(event, 'secondary')}
            >
              <label id={secondaryLabelId} htmlFor={secondaryTextareaId}>
                <span>Sample response (optional)</span>
              </label>
              <div className={`sample-import-upload-row ${secondaryIngest.hostClassName}`}>
                <DropIngestOverlay phase={secondaryIngest.phase} label={secondaryIngest.label} inline />
                <input
                  ref={secondaryFileRef}
                  type="file"
                  accept=".txt,.json,.http,.log"
                  multiple={supportsMultiSecondary(format)}
                  hidden
                  onChange={e => {
                    const files = Array.from(e.target.files || [])
                    if (files.length > 0) handleFilesLoad(files, 'secondary')
                    e.target.value = ''
                  }}
                />
                <button type="button" className="btn btn-secondary btn-sm" onClick={() => handleBrowseSample('secondary')}>
                  {supportsMultiSecondary(format) ? 'Upload Response Files' : 'Upload Response File'}
                </button>
                <span className="sample-import-drop-hint">{supportsMultiSecondary(format) ? 'or drag files here' : 'or drag a file here'}</span>
                {secondaryFileName && <span className="sample-import-file-name">{secondaryFileName}</span>}
              </div>
              {secondaryFileNames.length > 0 && (
                <div className="sample-import-upload-summary">
                  <p>{describeMergedFiles(format, 'secondary', secondaryFileNames, secondaryMergedCount)}</p>
                  <div className="sample-import-file-list">
                    {secondaryFileNames.map((name) => <span key={name} className="sample-import-file-chip">{name}</span>)}
                  </div>
                </div>
              )}
              <textarea id={secondaryTextareaId} aria-label="Sample response (optional)" value={secondaryContent} onChange={e => { invalidateSampleSource(); setSecondaryContent(e.target.value) }} rows={10} spellCheck={false} />
            </div>
          )}
        </div>
      </div>

      <div className="sample-import-card">
        <div className="sample-import-section-header">
          <div>
            <h3>2. Script details</h3>
            <p>Name your script and optional base URL override; advanced timeouts, pacing, headers, and auth sit below.</p>
          </div>
        </div>

        <div className="sample-import-grid two-col">
          <label className="sample-import-field" data-help-topic="import.script_name">
            <span>Script name</span>
            <input value={options.name} onChange={e => updateOption('name', e.target.value)} placeholder="Order Flow Sample" />
          </label>
          <label className="sample-import-field" data-dsl-field="config.base_url">
            <span>Base URL override</span>
            <input value={options.base_url} onChange={e => updateOption('base_url', e.target.value)} placeholder="https://api.example.com" />
          </label>
        </div>

        <details className="sample-import-advanced-options" open={options.auth_type !== 'none'}>
          <summary>Advanced runtime & HTTP options</summary>
          <p className="sample-import-subtitle">Changing these after inspection flags the current draft so you can regenerate cleanly.</p>
          <div className="sample-import-grid three-col">
            <label className="sample-import-field" data-dsl-field="config.http.request_timeout_ms">
              <span>Request timeout (ms)</span>
              <input value={options.request_timeout_ms} onChange={e => updateOption('request_timeout_ms', e.target.value)} inputMode="numeric" />
              <DurationHint valueMs={Number(options.request_timeout_ms) || undefined} />
            </label>

            <label className="sample-import-field" data-dsl-field="config.think_time.mean_ms">
              <span>Think time (ms)</span>
              <input value={options.think_time_ms} onChange={e => updateOption('think_time_ms', e.target.value)} inputMode="numeric" />
              <DurationHint valueMs={Number(options.think_time_ms) || undefined} />
            </label>
            <label className="sample-import-field">
              <span>Pacing</span>
              <select value={options.pacing_type} onChange={e => updateOption('pacing_type', e.target.value as PacingType)}>
                <option value="none">None</option>
                <option value="fixed_delay">Fixed delay</option>
              </select>
            </label>
            <label className="sample-import-field">
              <span>Pacing delay (ms)</span>
              <MillisecondsInput
                valueMs={options.pacing_delay_ms.trim() === '' ? undefined : Number(options.pacing_delay_ms)}
                emptyWhenUndefined
                onChangeMs={valueMs => updateOption('pacing_delay_ms', valueMs === undefined ? '' : String(valueMs))}
                disabled={options.pacing_type !== 'fixed_delay'}
              />
            </label>

            <label className="sample-import-field">
              <span>Authentication</span>
              <select value={options.auth_type} onChange={e => updateOption('auth_type', e.target.value as AuthType)}>
                <option value="none">None</option>
                <option value="basic">Basic</option>
                <option value="bearer">Bearer</option>
              </select>
            </label>
            <label className="sample-import-field" data-dsl-field="config.http.user_agent">
              <span>User agent</span>
              <input value={options.user_agent} onChange={e => updateOption('user_agent', e.target.value)} placeholder="APEX Load Sample Import" />
            </label>
            <label className="sample-import-field" data-dsl-field="config.error_handling.max_retries">
              <span>Max retries</span>
              <input value={options.max_retries} onChange={e => updateOption('max_retries', e.target.value)} inputMode="numeric" />
            </label>

            {options.auth_type === 'basic' && (
              <>
                <label className="sample-import-field">
                  <span>Auth username</span>
                  <input value={options.auth_username} onChange={e => updateOption('auth_username', e.target.value)} />
                </label>
                <label className="sample-import-field">
                  <span>Auth password</span>
                  <input type="text" value={options.auth_password} onChange={e => updateOption('auth_password', e.target.value)} autoComplete="off" spellCheck={false} placeholder="Password or {{secret.LOGIN_PASSWORD}}" />
                  <small>Enter a literal password or a <code>{'{{secret.NAME}}'}</code> reference.</small>
                </label>
              </>
            )}

            {options.auth_type === 'bearer' && (
              <label className="sample-import-field sample-import-span-2">
                <span>Bearer token</span>
                <input type="text" value={options.auth_token} onChange={e => updateOption('auth_token', e.target.value)} autoComplete="off" spellCheck={false} placeholder="Token or {{secret.API_TOKEN}}" />
                <small>Enter a literal token or a <code>{'{{secret.NAME}}'}</code> reference.</small>
              </label>
            )}

            <label className="sample-import-field sample-import-span-3" data-dsl-field="config.http.default_headers">
              <span>Default headers (JSON object, optional)</span>
              <textarea value={options.default_headers} onChange={e => updateOption('default_headers', e.target.value)} rows={5} spellCheck={false} placeholder='{"x-tenant-id":"demo"}' />
            </label>
          </div>

          <div className="sample-import-toggles">
            <label className="sample-toggle"><input type="checkbox" checked={options.include_assertions} onChange={e => updateOption('include_assertions', e.target.checked)} />Infer status assertions</label>
            <label className="sample-toggle"><input type="checkbox" checked={options.infer_extractors} onChange={e => updateOption('infer_extractors', e.target.checked)} />Infer extractors and correlation variables</label>
            {format === 'har' && <label className="sample-toggle"><input type="checkbox" checked={options.include_static_assets} onChange={e => updateOption('include_static_assets', e.target.checked)} />Include static assets</label>}
            <label className="sample-toggle"><input type="checkbox" checked={options.continue_on_error} onChange={e => updateOption('continue_on_error', e.target.checked)} />Continue on error</label>
          </div>
          {format === 'har' && <HTTPVersionModeField value={options.http_version_mode} onChange={mode => updateOption('http_version_mode', mode)} />}
        </details>
      </div>

      <div className="sample-import-actions">
        <button className="btn btn-primary btn-lg" onClick={handleConvert} disabled={converting || !primaryContent.trim()}>
          {converting ? <><span className="spinner" /> Converting…</> : 'Inspect & review'}
        </button>
        <button className="btn btn-secondary" onClick={() => handleFormatChange(format)}>Reset Template</button>
      </div>

      </fieldset></details>
      {error && <div className="sample-import-error" role="alert">{error}</div>}
      {result && reviewedScript && (
        <div className="sample-import-result">
          {optionsStale && (
            <div className="settings-notice" role="status">
              Conversion options changed since this review was generated.{' '}
              <button type="button" className="btn btn-secondary btn-sm" onClick={handleConvert} disabled={converting || !primaryContent.trim()}>
                Re-convert sample
              </button>
            </div>
          )}
          <ScriptImportReview
            tabbed
            dataContent={!savedResult && importFileAssets.length > 0 ? <ImportFileAssets
              script={reviewedScript}
              disabled={internalReviewBusy || saving || pendingAssetUploads > 0}
              upload={async (source, file) => {
                setMessageError('')
                const uploadContext = { session: assetSessionRef.current, projectId }
                inFlightUploadContextRef.current = uploadContext
                setPendingAssetUploads(count => count + 1)
                try {
                  const response = await api.uploadImportAsset(importAssetID(reviewedScript), file, {
                    project_id: projectId,
                    name: source.name,
                    content_type: source.content_type || file.type || undefined,
                  })
                  return response.data_source
                } catch (uploadError) {
                  if (inFlightUploadContextRef.current === uploadContext) {
                    inFlightUploadContextRef.current = null
                  }
                  throw uploadError
                } finally {
                  setPendingAssetUploads(count => Math.max(0, count - 1))
                }
              }}
              onUploaded={mergedScript => {
                const uploadContext = inFlightUploadContextRef.current
                inFlightUploadContextRef.current = null
                if (!uploadContext) return
                handleAssetUploaded(mergedScript, uploadContext.session, uploadContext.projectId)
              }}
            /> : undefined}

            title="Review Generated Script"
            reviewGeneration={reviewScope}
            subtitle={`${countLabel(result.stats.converted_actions, 'action')} derived from ${countLabel(result.stats.total_requests, 'request sample')}.`}
            script={reviewedScript}
            warnings={result.warnings}
            unsupportedElements={result.unsupported_elements}
            diagnostics={result.diagnostics}
            reviewSections={result.review_sections}
            parameterization={result.parameterization}
            onParameterizationApplied={handleParameterizationApplied}
            onTransportApplied={savedResult ? undefined : (updated, importDraftExpiresAt) => handleParameterizationApplied(updated, [], [], importDraftExpiresAt)}
            transportDiagnostics={result.diagnostics}
            extraReferenceContent={offloadToRail ? <ImportConversionDetails facts={conversionDetailsFacts} /> : undefined}
            extraReferenceKey={offloadToRail ? conversionDetailsFacts.map(fact => `${fact.label}:${fact.value}`).join('|') : undefined}
            onSettingsBusyChange={setSettingsEditing}
            onSettingsApplied={updated => handleParameterizationApplied(updated.script, [], [], updated.import_draft_expires_at, updated.secret_binding_requirements || [], updated.script.metadata?.import?.preserved?.replay_preflight as ReplayPreflight | undefined)}
            settingsDisabled={Boolean(savedResult)}
            secretBindingRequirements={result.secret_binding_requirements}
            onSecretBindingsApply={handleSecretBindingsApply}
            sharedValues={result.shared_values}
            existingScripts={{ choices: saveChoices, labels: [reviewedScript.name] }}
            sharedValueScripts={result.scripts}
            onSharedValuesApplied={handleSharedValuesApplied}
            projectId={projectId}
            sourceSecretSessionId={result.source_secret_session_id}
            sourceSecretSessionExpiresAt={result.source_secret_session_expires_at}
            sourceSecretMigrationAllowed={result.source_secret_migration_allowed}
            importDraftExpiresAt={result.import_draft_expires_at}
            credentialReviewRef={credentialReviewRef}
            saving={saving}
            reviewBusy={pendingAssetUploads > 0}
            onReviewBusyChange={setInternalReviewBusy}
            saveDisabled={Boolean(savedResult) || hasMissingFileAssets}
            saveLabel={savedResult ? 'Saved to script library' : 'Save draft'}
            saveDisabledReason={savedResult ? 'This script is already saved. Open it above or import more files.' : hasMissingFileAssets
              ? 'Upload every missing imported file asset before saving this script.'
              : undefined}
            onSave={handleSave}
            onEdit={onEdit && !savedResult ? handleEdit : undefined}
            editLabel={editRequiresCredentialPreservingSave ? 'Save and open in Visual Editor' : 'Open draft in Visual Editor'}
            previewAside={sourceReview ? <SourceMappingReview sourceReview={sourceReview} script={reviewedScript} projectId={projectId} title="Source Comparison" /> : undefined}
          >
            {replayPreflight && (
              <div className="sample-import-preflight">
                <ReplayPreflightCard preflight={replayPreflight} />
              </div>
            )}

            {(!offloadToRail || !railHost.reviewPanelVisible) && <ImportConversionDetails facts={conversionDetailsFacts} />}
          </ScriptImportReview>
        </div>
      )}
    </div>
  )
}

// A request timeout of 0 means "no value" to the runtime (it falls back to its own default), so
// only a positive whole number of milliseconds is a timeout; an empty field keeps the form default.
function parseRequestTimeoutMs(value: string): number | undefined {
  const trimmed = value.trim()
  if (!/^\d+$/.test(trimmed)) return undefined
  const parsed = Number(trimmed)
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : undefined
}

// Typed default headers layer over the converter's by header name (case-insensitive), so a typed
// header replaces a converter header of the same name and every other converter header is kept.
function mergeDefaultHeaders(converterHeaders: Record<string, string> | undefined, typedHeaders: Record<string, string>) {
  const typedNames = new Set(Object.keys(typedHeaders).map(name => name.toLowerCase()))
  const kept = Object.fromEntries(Object.entries(converterHeaders || {}).filter(([name]) => !typedNames.has(name.toLowerCase())))
  return { ...kept, ...typedHeaders }
}

function parseDefaultHeaders(value: string, validateOnly = false) {
  if (!value.trim()) {
    return validateOnly ? true : null
  }
  try {
    const parsed = JSON.parse(value)
    if (!parsed || Array.isArray(parsed) || typeof parsed !== 'object') {
      return validateOnly ? false : null
    }
    const normalized: Record<string, string> = {}
    Object.entries(parsed).forEach(([key, entryValue]) => {
      normalized[key] = String(entryValue)
    })
    return validateOnly ? true : normalized
  } catch {
    return validateOnly ? false : null
  }
}
