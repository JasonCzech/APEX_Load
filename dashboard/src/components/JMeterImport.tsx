import { useUnsavedWorkGuard } from '../hooks/NavigationGuardProvider'
import { useHasTopbarContributionProvider } from '../hooks/TopbarContributionProvider'
import { importSourceName } from '../appTopbar'
import JMeterBatchRepairs, { type JMeterBatchRepairRequest } from './JMeterBatchRepairs'
import ImportRepairSuggestions from './ImportRepairSuggestions'
import { JMETER_CREDENTIAL_GATE_CODES, jmeterBatchRepairLabel, jmeterDiagnosticsWithGuidance, jmeterIssueAction, jmeterScriptIndex, jmeterSourceGroupIndex, jmeterSuggestionInFormWords, jmeterSuggestionTarget } from './jmeterIssueActions'
import { importActionEntries } from './importReviewIssues'
import JMeterMessagingPreview from './JMeterMessagingPreview'
import JMeterSourceComments from './JMeterSourceComments'
import { countLabel } from '../utils/numberFormat'
import JMeterScenarioRuntimeEditor from './JMeterScenarioRuntimeEditor'
import { ImportConversionDetails } from './ImportConversionDetails'
import ImportWorkflowGuide from './ImportWorkflowGuide'
import ImportSaveConfirmation from './ImportSaveConfirmation'
import { formatBytes } from './settingsPageFormatters'
import { importScenarioName, useImportScenario } from './useImportScenario'
import { useImportSaveOutcome, type ImportSaveDestination } from './useImportSaveOutcome'
import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { useApi } from '../hooks/useApi'
import { ApiError } from '../hooks/apiClient'
import { batchSecretKey, generatedParameterCount, jmeterScenarioPopulation, jmeterSourceComments, summarizeImportExtractors, summarizeSupportMatrix, summarizeSupportMatrixEntries } from './jmeterImportUtils'
import { type JMeterBatchRepairResponse, type JMeterImportResult as ImportResult, type JMeterSupportMatrixEntry, type JMeterSupportMatrixResponse, type SecretBindingSelection, type SharedValues, type SupportMatrix } from '../types/scriptImports'
import { type ScriptDefinition, type SourceReview } from '../types/scripts'
import { type StoredScript } from '../types'
import { getErrorMessage } from '../utils/errorUtils'
import { isDesktopSurface } from '../desktop/desktopBridge'
import { canUseNativeDialogs, filesFromDroppedPaths, nativeFileReadErrorMessage, pickFilesViaBridge, shouldUseBrowserFileFallback } from '../desktop/desktopFiles'
import { useDesktopFileDrop } from '../desktop/useDesktopFileDrop'
import DropIngestOverlay from './DropIngestOverlay'
import { describeWorking, useDropIngestFeedback } from './dropIngestFeedback'
import {
  type ImportCoverageData,
  type ImportCoverageTone,
  useImportReviewRailHost,
  usePublishImportCoverage,
  usePublishImportReviewRail,
} from './importRightRailState'
import ParameterizationReview from './ParameterizationReview'
import ScriptImportReview from './ScriptImportReview'
import ImportFileAssets from './ImportFileAssets'
import { fileAssetSources, importAssetID } from './importFileAssetUtils'
import { useImportSaveChoices } from './importReimport'
import { type SecretBindingReviewHandle } from './SecretBindingReview'
import SourceMappingReview from './SourceMappingReview'
import { withFallbackPersistedScripts } from './importSaveUtils'
import { useImportReviewGeneration } from './importReviewGeneration'
import { type ImportedSaveResult } from './useScriptsAuthoringState'
import { refreshedSecretBindingRequirements, replaceSecretBindingRequirementsForScript, secretBindingRequirementsForScript } from './secretBindingUtils'
import { credentialPreservingImportDraftRequiresSave, earliestImportDraftExpiry } from './protectedImportSession'
import { useSourceSecretSessionLifecycle } from './sourceSecretSessionLifecycle'
import JMeterBatchSecretMigration, { type MigratedBatchSecret } from './JMeterBatchSecretMigration'
import './EnterpriseArchiveImport.css'
import { useSuggestImportFolderName } from './importDestinationContext'
import { validateImportFileSize } from '../utils/importSizeLimits'

interface Props {
  initialFile?: File | null
  projectId?: string
  folderId?: string | null
  onImported?: (result: ImportedSaveResult) => void
  onEdit?: (script: ScriptDefinition) => void
  onRegisterDraftSave?: (handler: ((saved: StoredScript) => void) | null) => void
  onClose?: () => void
  onOperationBusyChange?: (busy: boolean) => void
}

type ReviewMode = 'validation' | 'conversion'

const JMETER_ASSET_PAGE_SIZE = 50
const JMETER_EXTRACTOR_PAGE_SIZE = 100

function getPrimaryScript(result: ImportResult | null): ScriptDefinition | null {
  return result?.script || result?.scripts?.[0] || null
}

function buildFallbackPrimaryScript(name: string): ScriptDefinition {
  return {
    name,
    version: '1.0.0',
    protocol: 'http',
    config: { base_url: '' },
    actions: [],
  }
}

function sourceReviewForJMeter(result?: ImportResult | null, script?: ScriptDefinition | null): SourceReview | null {
  const metadataReview = script?.metadata?.import?.preserved?.source_review as SourceReview | undefined
  const review = result?.source_review || metadataReview
  if (!review || (!Array.isArray(review.source_files) && !Array.isArray(review.mappings))) return null
  return review
}

export default function JMeterImport({ initialFile, projectId, folderId, onImported, onEdit, onRegisterDraftSave, onClose, onOperationBusyChange }: Props) {
  const api = useApi()
  const hasTopbar = useHasTopbarContributionProvider()
  const importScenario = useImportScenario(projectId)
  const sourceSecretSessions = useSourceSecretSessionLifecycle(api.discardImportSecretSession)
  const fileRef = useRef<HTMLInputElement>(null)
  const dropzoneRef = useRef<HTMLDivElement>(null)
  const sourceOptionsRef = useRef<HTMLDetailsElement>(null)
  const timestampPolicyRef = useRef<HTMLSelectElement>(null)
  const [batchRepairRequest, setBatchRepairRequest] = useState<JMeterBatchRepairRequest | null>(null)
  // Recorded credential values a batch review migrated into Project Secrets,
  // for the bind repairs that follow; scoped to the batch they came from.
  const [migratedBatchSecrets, setMigratedBatchSecrets] = useState<{ batchId: string; secrets: MigratedBatchSecret[] } | null>(null)
  const [file, setFile] = useState<File | null>(null)
  useSuggestImportFolderName(file?.name)
  const [dragOver, setDragOver] = useState(false)
  const [workingMode, setWorkingMode] = useState<'convert' | 'validate' | null>(null)
  // Destructured for stable callback identity — the native drop handler is a
  // useDesktopFileDrop dependency and must not change every render. While the
  // plan is being validated or converted the zone says so, in the verb of the
  // button that started it.
  const { phase: ingestPhase, label: ingestLabel, hostClassName: ingestHostClass, begin: beginIngest, succeed: succeedIngest, fail: failIngest } = useDropIngestFeedback({
    workingLabel: file && workingMode ? describeWorking(workingMode === 'validate' ? 'Validating' : 'Converting', file.name) : undefined,
  })
  const [saving, setSaving] = useState(false)
  const saveInFlightRef = useRef<{
    result: ImportResult
    projectId: string | undefined
    file: File | null
  } | null>(null)
  const [error, setError] = useState('')
  // The result whose scenario draft the save refused because its scripts need
  // review first, and where that save was headed; it offers to save the
  // scripts without the scenario.
  const [scenarioRefused, setScenarioRefused] = useState<{ result: ImportResult; destination: ImportSaveDestination } | null>(null)
  const [notice, setNotice] = useState('')
  const [supportMatrix, setSupportMatrix] = useState<SupportMatrix | null>(null)
  const [supportEntries, setSupportEntries] = useState<JMeterSupportMatrixEntry[]>([])
  const [supportNotes, setSupportNotes] = useState<string[]>([])
  const [reviewMode, setReviewMode] = useState<ReviewMode | null>(null)
  const [result, setResult] = useState<ImportResult | null>(null)
  const latestResultRef = useRef<ImportResult | null>(result)
  latestResultRef.current = result
  const selectedFileRef = useRef<File | null>(file)
  selectedFileRef.current = file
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
  // The converted draft lives only in this review until it is saved.
  useUnsavedWorkGuard('JMeterImport', 'JMeter import review', Boolean(result) && !savedResult, () => undefined)
  const reviewProjectIdRef = useRef(projectId)
  reviewProjectIdRef.current = projectId
  const [parameterizationApplyingByScript, setParameterizationApplyingByScript] = useState<Record<string, boolean>>({})
  const [parameterizationScriptIndex, setParameterizationScriptIndex] = useState(0)
  // The generated script the Runtime tab's settings table shows.
  const [settingsScriptIndex, setSettingsScriptIndex] = useState(0)
  const [assetPage, setAssetPage] = useState(0)
  const [extractorPage, setExtractorPage] = useState(0)
  const parameterizationApplying = Object.values(parameterizationApplyingByScript).some(Boolean)
  const [settingsEditing, setSettingsEditing] = useState(false)
  const [credentialActionInProgress, setCredentialActionInProgress] = useState(false)
  const [pendingAssetUploads, setPendingAssetUploads] = useState(0)
  // The batch request that raised credentialActionInProgress. A review reset
  // clears it, so a request that settles after its review was replaced does
  // not unlock a request the newer review started.
  const credentialBusyOwnerRef = useRef<string | null>(null)
  const setCredentialBusy = useCallback((owner: string, busy: boolean) => {
    if (!busy && credentialBusyOwnerRef.current !== owner) return
    credentialBusyOwnerRef.current = busy ? owner : null
    setCredentialActionInProgress(busy)
  }, [])
  const credentialReviewRef = useRef<SecretBindingReviewHandle | null>(null)
  const fileAcceptSeqRef = useRef(0)
  const operationBusy = workingMode !== null || saving || parameterizationApplying || credentialActionInProgress || pendingAssetUploads > 0
  const sourceMutationLocked = settingsEditing || saving
  const sourceMutationLockedRef = useRef(sourceMutationLocked)
  sourceMutationLockedRef.current = sourceMutationLocked
  useEffect(() => {
    onOperationBusyChange?.(operationBusy)
    return () => onOperationBusyChange?.(false)
  }, [onOperationBusyChange, operationBusy])
  const invalidateReview = useCallback(() => {
    fileAcceptSeqRef.current += 1
    sourceSecretSessions.clear('review')
    advanceReviewGeneration()
    setWorkingMode(null)
    setMigratedBatchSecrets(null)
    // Invalidating the visible review does not cancel an HTTP save already in
    // flight. Its physical fence stays raised until that promise settles.
    setResult(null)
    setReviewMode(null)
    setNotice('')
    setParameterizationApplyingByScript({})
    setParameterizationScriptIndex(0)
    setSettingsScriptIndex(0)
    setAssetPage(0)
    setExtractorPage(0)
    credentialBusyOwnerRef.current = null
    setCredentialActionInProgress(false)
  }, [advanceReviewGeneration, sourceSecretSessions])
  useEffect(() => () => {
    // Route transitions can unmount this importer without invoking Back.
    // Fence any completed persistence response from navigating over the next
    // authoring surface while still publishing it for a library refresh.
    fileAcceptSeqRef.current += 1
    reviewGenerationRef.current += 1
  }, [reviewGenerationRef])
  const [options, setOptions] = useState({
    name: '',
    base_url: '',
    time_mode: '',
    timezone: '',
    variable_bindings: {} as Record<string, string>,
    include_assertions: true,
    scenario_draft: true,
  })
  const previousProjectIdRef = useRef(projectId)
  useEffect(() => {
    if (previousProjectIdRef.current === projectId) return
    previousProjectIdRef.current = projectId
    repairEvidenceRef.current = null
    invalidateReview()
  }, [invalidateReview, projectId])
  const importCoverageData = useMemo<ImportCoverageData | null>(() => {
    const toneForJMeterKey = (key: string): ImportCoverageTone => {
      switch (key) {
        case 'mapped':
          return 'info'
        case 'supported':
          return 'success'
        case 'review_required':
        case 'partial':
          return 'warning'
        case 'adapter_required':
          return 'danger'
        default:
          return 'neutral'
      }
    }
    const nextCoverageSections = summarizeSupportMatrixEntries(supportEntries)
    if (nextCoverageSections.length > 0) {
      return {
        subtitle: 'Mapped, review-required, adapter-required, and unsupported constructs',
        sections: nextCoverageSections.map(section => ({
          key: section.key,
          tone: toneForJMeterKey(section.key),
          title: section.title,
          unitSingular: 'construct',
          unitPlural: 'constructs',
          preview: section.preview,
          hint: section.hint,
          items: section.items.map(item => ({
            id: item.id,
            label: item.construct,
            detail: item.notes,
          })),
        })),
        notes: supportNotes,
      }
    }
    if (supportMatrix) {
      const nextSupportSections = summarizeSupportMatrix(supportMatrix)
      return {
        subtitle: 'HTTP-first migration with partial SOAP promotion',
        sections: nextSupportSections.map(section => ({
          key: section.key,
          tone: toneForJMeterKey(section.key),
          title: section.title,
          unitSingular: section.itemLabel.replace(/s$/, ''),
          unitPlural: section.itemLabel,
          preview: section.preview,
          items: section.items.map((item, index) => ({
            id: `${section.key}-${index}`,
            label: item,
          })),
        })),
        notes: supportNotes,
      }
    }
    return null
  }, [supportEntries, supportMatrix, supportNotes])
  usePublishImportCoverage(importCoverageData)
  const extractorSummary = summarizeImportExtractors(result?.scripts || [])
  const primaryScript = getPrimaryScript(result)
  const sourceReview = sourceReviewForJMeter(result, primaryScript)
  const repairEvidenceRef = useRef<ImportResult | null>(null)
  if (result) repairEvidenceRef.current = result
  const unresolvedVariables = [...new Set((repairEvidenceRef.current?.scripts || []).flatMap(script => importActionEntries(script).flatMap(({ action }) => Array.isArray(action.metadata?.missing_variables) ? action.metadata.missing_variables.filter((name): name is string => typeof name === 'string') : [])))]
  const declaredVariables = repairEvidenceRef.current?.summary?.variables_discovered || []
  // Kept across the invalidation a policy change causes, so the hint stays
  // until the next inspection applies the policy.
  const timestampPolicyRequired = Boolean(repairEvidenceRef.current?.diagnostics?.some(item => item.code === 'jmeter_timestamp_timezone_required'))
  const timestampPolicyHint = !timestampPolicyRequired ? ''
    : !options.time_mode ? 'This plan sends timestamps labelled UTC (a literal Z) from the local clock, which blocks replay. Choose a policy, then select Inspect & review again: the new inspection replaces the current review.'
      : !result ? 'Select Inspect & review to apply this timestamp policy.' : ''
  const parameterization = result?.parameterization
  // Stable across renders: the review keys its issue state on these diagnostics.
  const resultDiagnostics = result?.diagnostics
  const resultSuggestions = result?.repair_suggestions
  const reviewDiagnostics = useMemo(() => jmeterDiagnosticsWithGuidance(resultDiagnostics, resultSuggestions), [resultDiagnostics, resultSuggestions])
  const railHost = useImportReviewRailHost()
  const offloadToRail = railHost.hosted
  const resultScripts = result?.scripts || []
  const saveChoices = useImportSaveChoices(result?.existing_scripts)
  const selectReviewScriptIndex = useCallback((nextIndex: number) => {
    const clamped = Math.max(0, Math.min(resultScripts.length - 1, nextIndex))
    setSettingsScriptIndex(clamped)
    setParameterizationScriptIndex(clamped)
  }, [resultScripts.length])
  const safeParameterizationScriptIndex = Math.min(parameterizationScriptIndex, Math.max(0, resultScripts.length - 1))
  const parameterizationScript = resultScripts[safeParameterizationScriptIndex]
  const safeSettingsScriptIndex = Math.min(settingsScriptIndex, Math.max(0, resultScripts.length - 1))
  const settingsScript = resultScripts.length > 1 ? resultScripts[safeSettingsScriptIndex] : undefined
  const fallbackPrimaryScriptName = result?.summary?.file_name || file?.name || 'Imported JMeter Plan'
  const fallbackPrimaryScript = useMemo(
    () => buildFallbackPrimaryScript(fallbackPrimaryScriptName),
    [fallbackPrimaryScriptName],
  )
  const activeReviewedScript = offloadToRail && result && !result.batch && resultScripts.length > 1
    ? (resultScripts[safeSettingsScriptIndex] || primaryScript)
    : primaryScript
  const showMultiScriptInRail = offloadToRail && railHost.reviewPanelVisible && Boolean(result && !result.batch && resultScripts.length > 1)
  const assetPageCount = Math.max(1, Math.ceil(resultScripts.length / JMETER_ASSET_PAGE_SIZE))
  const safeAssetPage = Math.min(assetPage, assetPageCount - 1)
  const assetPageStart = safeAssetPage * JMETER_ASSET_PAGE_SIZE
  const visibleAssets = resultScripts.slice(assetPageStart, assetPageStart + JMETER_ASSET_PAGE_SIZE)
  const multiScriptBusy = settingsEditing || saving || workingMode !== null || parameterizationApplying || credentialActionInProgress
  usePublishImportReviewRail(
    'host',
    showMultiScriptInRail
      ? {
          active: true,
          scriptsSection: {
            title: 'Generated scripts',
            countLabel: String(resultScripts.length),
            listAriaLabel: 'Generated JMeter scripts',
            pickerLabel: 'Active thread-group script',
            pickerDisabled: multiScriptBusy,
            selectedId: String(safeSettingsScriptIndex),
            onSelectById: (id: string) => selectReviewScriptIndex(Number(id)),
            pickerOptions: resultScripts.map((script, index) => ({
              id: String(index),
              label: `${index + 1}. ${script.name}`,
            })),
            items: visibleAssets.map((script, idx) => {
              const index = assetPageStart + idx
              return {
                id: String(index),
                title: script.name,
                statusLabel: script.protocol,
                meta: `${countLabel(script.actions?.length || 0, 'action')} · ${countLabel(script.data_sources?.length || 0, 'data source')}`,
                selected: index === safeSettingsScriptIndex,
                disabled: multiScriptBusy,
                onSelect: () => selectReviewScriptIndex(index),
              }
            }),
            pagination: resultScripts.length > JMETER_ASSET_PAGE_SIZE ? {
              ariaLabel: 'Generated JMeter script pages',
              statusText: `Showing ${assetPageStart + 1}–${Math.min(assetPageStart + JMETER_ASSET_PAGE_SIZE, resultScripts.length)} of ${resultScripts.length}`,
              prevLabel: 'Previous scripts',
              nextLabel: 'Next scripts',
              prevDisabled: safeAssetPage === 0,
              nextDisabled: safeAssetPage >= assetPageCount - 1,
              onPrev: () => setAssetPage(page => Math.max(0, page - 1)),
              onNext: () => setAssetPage(page => Math.min(assetPageCount - 1, page + 1)),
            } : undefined,
          },
        }
      : null,
    [
      showMultiScriptInRail,
      result,
      safeSettingsScriptIndex,
      assetPageStart,
      safeAssetPage,
      assetPageCount,
      multiScriptBusy,
      selectReviewScriptIndex,
    ],
  )
  const extractorPageCount = Math.max(1, Math.ceil(extractorSummary.length / JMETER_EXTRACTOR_PAGE_SIZE))
  const safeExtractorPage = Math.min(extractorPage, extractorPageCount - 1)
  const extractorPageStart = safeExtractorPage * JMETER_EXTRACTOR_PAGE_SIZE
  const visibleExtractors = extractorSummary.slice(extractorPageStart, extractorPageStart + JMETER_EXTRACTOR_PAGE_SIZE)
  const editRequiresCredentialPreservingSave = credentialPreservingImportDraftRequiresSave(
    result,
    primaryScript,
    result?.secret_binding_requirements,
  )
  const desktop = isDesktopSurface()
  const [browserPickerFallback, setBrowserPickerFallback] = useState(false)
  const nativeDialogs = desktop && canUseNativeDialogs() && !browserPickerFallback

  useEffect(() => {
    let cancelled = false

    api.getJMeterSupportMatrix()
      .then((response: JMeterSupportMatrixResponse) => {
        if (!cancelled) {
          setSupportMatrix(response.support_matrix || null)
          setSupportEntries(Array.isArray(response.support_matrix_entries) ? response.support_matrix_entries : [])
          setSupportNotes(Array.isArray(response.notes) ? response.notes : response.support_matrix?.notes || [])
        }
      })
      .catch(() => {
        if (!cancelled) {
          setSupportMatrix(null)
          setSupportEntries([])
          setSupportNotes([])
        }
      })

    return () => {
      cancelled = true
    }
  }, [api])

  const applyAcceptedJMeterFile = useCallback((nextFile: File) => {
    invalidateReview()
    repairEvidenceRef.current = null
    setOptions(prev => ({ ...prev, variable_bindings: {} }))
    setFile(nextFile)
    setError('')
    setNotice('')
  }, [invalidateReview])

  const acceptFile = useCallback((nextFile?: File, fromDrop = false): boolean => {
    if (sourceMutationLockedRef.current) return false
    if (!nextFile) return false
    const sizeCheck = validateImportFileSize('jmeter', nextFile)
    if (!sizeCheck.ok) {
      if (fromDrop) failIngest()
      setError(sizeCheck.message)
      return false
    }
    const seq = ++fileAcceptSeqRef.current
    const lowerName = nextFile.name.toLowerCase()
    if (lowerName.endsWith('.xml')) {
      if (typeof nextFile.slice === 'function' && typeof nextFile.slice(0, 8192).text === 'function') {
        void nextFile.slice(0, 8192).text().then(sample => {
          if (fileAcceptSeqRef.current !== seq || sourceMutationLockedRef.current) return
          if (/<jmeterTestPlan\b/i.test(sample)) {
            applyAcceptedJMeterFile(nextFile)
            if (fromDrop) succeedIngest(`Added ${nextFile.name}`)
          } else {
            if (fromDrop) failIngest()
            setError('That XML file is not a JMeter <jmeterTestPlan> test plan.')
          }
        }).catch(() => {
          if (fileAcceptSeqRef.current !== seq) return
          if (fromDrop) failIngest()
          setError('Unable to read XML test plan header.')
        })
        return true
      }
      applyAcceptedJMeterFile(nextFile)
      return true
    }
    if (!lowerName.endsWith('.jmx') && !lowerName.endsWith('.zip') && !lowerName.endsWith('.usz')) {
      setError('Please upload a JMeter .jmx / <jmeterTestPlan> .xml test plan, a .zip archive containing JMX plans, or a LoadRunner Enterprise JMeter .usz.')
      return false
    }
    applyAcceptedJMeterFile(nextFile)
    return true
  }, [applyAcceptedJMeterFile, failIngest, succeedIngest])

  useEffect(() => {
    if (initialFile) {
      acceptFile(initialFile)
    }
  }, [acceptFile, initialFile])

  const acceptPickedWithFeedback = useCallback((picked?: File) => {
    if (acceptFile(picked, true)) {
      if (picked && !picked.name.toLowerCase().endsWith('.xml')) succeedIngest(`Added ${picked.name}`)
    } else failIngest()
  }, [acceptFile, failIngest, succeedIngest])

  const handleNativeJMeterPaths = useCallback((paths: string[]) => {
    beginIngest()
    void filesFromDroppedPaths(paths).then(files => {
      setDragOver(false)
      acceptPickedWithFeedback(files.find(next => /\.(?:jmx|xml|zip|usz)$/i.test(next.name)) || files[0])
    }).catch(error => {
      setDragOver(false)
      failIngest()
      setError(nativeFileReadErrorMessage(error))
      if (shouldUseBrowserFileFallback(error)) setBrowserPickerFallback(true)
    })
  }, [acceptPickedWithFeedback, beginIngest, failIngest])
  useDesktopFileDrop(dropzoneRef, handleNativeJMeterPaths, desktop)

  const handleBrowse = useCallback(() => {
    if (sourceMutationLockedRef.current) return
    if (nativeDialogs) {
      void pickFilesViaBridge('.jmx,.xml,.zip,.usz').then(files => {
        acceptFile(files.find(next => /\.(?:jmx|xml|zip|usz)$/i.test(next.name)) || files[0])
      }).catch(error => {
        setError(nativeFileReadErrorMessage(error))
        if (shouldUseBrowserFileFallback(error)) {
          setBrowserPickerFallback(true)
          fileRef.current?.click()
        }
      })
      return
    }
    fileRef.current?.click()
  }, [acceptFile, nativeDialogs])

  const handleDrop = (event: React.DragEvent) => {
    event.preventDefault()
    setDragOver(false)
    if (sourceMutationLocked || desktop) return
    const droppedFiles = Array.from(event.dataTransfer.files)
    const dropped = droppedFiles[0]
    if (!dropped) return
    beginIngest()
    acceptPickedWithFeedback(dropped)
    if (droppedFiles.length > 1) {
      setNotice(`Loaded "${dropped.name}". ${droppedFiles.length - 1} additional file${droppedFiles.length === 2 ? ' was' : 's were'} skipped — bundle multi-plan imports into a .zip archive.`)
    }
  }

  const handleImport = async () => {
    if (!file) return
    if (!projectId) {
      setError('Select a project in the workspace selector, then inspect this file again. Your source and options have been retained.')
      return
    }
    const sourceGeneration = advanceReviewGeneration()
    const sourceProjectId = reviewProjectIdRef.current
    const sourceFile = file
    const requestIsCurrent = () => reviewGenerationRef.current === sourceGeneration
      && reviewProjectIdRef.current === sourceProjectId
      && selectedFileRef.current === sourceFile
    setWorkingMode('convert')
    setError('')
    setNotice('')
    setResult(null)
    setParameterizationScriptIndex(0)
    setSettingsScriptIndex(0)
    setAssetPage(0)
    setExtractorPage(0)
    try {
      const response = await api.importJMeter(file, {
        name: options.name || undefined,
        project_id: projectId,
        base_url: options.base_url || undefined,
        include_assertions: options.include_assertions,
        scenario_draft: options.scenario_draft,
        time_mode: options.time_mode,
        timezone: options.timezone,
        variable_bindings: Object.fromEntries(Object.entries(options.variable_bindings).filter(([, value]) => value)),
      })
      if (!requestIsCurrent()) {
        sourceSecretSessions.discardUnaccepted(sourceProjectId, response.source_secret_session_id)
        return
      }
      sourceSecretSessions.replace('review', sourceProjectId, response.source_secret_session_id)
      setResult(response)
      setReviewMode('conversion')
      setNotice('Conversion complete. Review the generated scripts, warnings, and assumptions before saving.')
    } catch (error: unknown) {
      if (requestIsCurrent()) {
        sourceSecretSessions.clear('review')
        setError(getErrorMessage(error, 'JMeter import failed'))
      }
    } finally {
      if (requestIsCurrent()) setWorkingMode(null)
    }
  }

  const handleValidate = async () => {
    if (!file) return
    if (!projectId) {
      setError('Select a project in the workspace selector, then inspect this file again. Your source and options have been retained.')
      return
    }
    const sourceGeneration = advanceReviewGeneration()
    const sourceProjectId = reviewProjectIdRef.current
    const sourceFile = file
    const requestIsCurrent = () => reviewGenerationRef.current === sourceGeneration
      && reviewProjectIdRef.current === sourceProjectId
      && selectedFileRef.current === sourceFile
    setWorkingMode('validate')
    setError('')
    setNotice('')
    setResult(null)
    setParameterizationScriptIndex(0)
    setSettingsScriptIndex(0)
    setAssetPage(0)
    setExtractorPage(0)
    try {
      const response = await api.validateJMeterImport(file, {
        name: options.name || undefined,
        project_id: projectId,
        base_url: options.base_url || undefined,
        include_assertions: options.include_assertions,
        scenario_draft: options.scenario_draft,
        time_mode: options.time_mode,
        timezone: options.timezone,
        variable_bindings: Object.fromEntries(Object.entries(options.variable_bindings).filter(([, value]) => value)),
      })
      if (!requestIsCurrent()) {
        sourceSecretSessions.discardUnaccepted(sourceProjectId, response.source_secret_session_id)
        return
      }
      sourceSecretSessions.replace('review', sourceProjectId, response.source_secret_session_id)
      setResult(response)
      setReviewMode('validation')
      setNotice('Validation complete. Review the generated scripts and warnings before saving.')
    } catch (error: unknown) {
      if (requestIsCurrent()) {
        sourceSecretSessions.clear('review')
        setError(getErrorMessage(error, 'JMeter validation failed'))
      }
    } finally {
      if (requestIsCurrent()) setWorkingMode(null)
    }
  }

  const handleParameterizationApplied = (scriptIndex: number) => (
    parameterizedScript: ScriptDefinition,
    _diffs: unknown[],
    _selectedIds: string[],
    importDraftExpiresAt?: string,
    refreshedRequirements?: ImportResult['secret_binding_requirements'],
  ) => {
    advanceReviewGeneration()
    setResult(prev => {
      if (!prev) return prev
      const scripts = (prev.scripts || []).map((script, index) => (index === scriptIndex ? parameterizedScript : script))
      const primary = scriptIndex === 0 ? parameterizedScript : prev.script
      const next = {
        ...prev,
        ...(refreshedRequirements ? { secret_binding_requirements: replaceSecretBindingRequirementsForScript(prev.secret_binding_requirements, scriptIndex, parameterizedScript, refreshedRequirements.map(requirement => ({ ...requirement, script_index: scriptIndex }))) } : {}),
        scripts,
        script: primary,
        ...(scripts.length === 1 ? { import_draft_expires_at: importDraftExpiresAt } : {}),
      }
      latestResultRef.current = next
      return next
    })
  }

  const handleSharedValuesApplied = (
    updatedScripts: ScriptDefinition[],
    _diffs: unknown[],
    refreshed?: SharedValues,
    importDraftExpiresAt?: (string | null)[],
  ) => {
    if (updatedScripts.length === 0) return
    advanceReviewGeneration()
    const rotatedExpiry = earliestImportDraftExpiry(importDraftExpiresAt)
    setResult(prev => {
      if (!prev) return prev
      const next = {
        ...prev,
        script: updatedScripts[0],
        scripts: updatedScripts,
        ...(refreshed ? { shared_values: refreshed } : {}),
        ...(rotatedExpiry ? { import_draft_expires_at: rotatedExpiry } : {}),
      }
      latestResultRef.current = next
      return next
    })
    setNotice('Collection values updated every generated script. Review the changes before saving.')
  }

  const handleSaveConverted = async (destination: ImportSaveDestination = 'stay', withoutScenario = false) => {
    if (savedResult) return
    const publish = (result: ImportedSaveResult) => publishSaved(result, destination)
    const resultToSave = latestResultRef.current
    if (!resultToSave?.scripts?.length || saveInFlightRef.current) return
    const sourceGeneration = reviewGenerationRef.current
    const sourceProjectId = reviewProjectIdRef.current
    const sourceFile = selectedFileRef.current
    const requestIsCurrent = () => reviewGenerationRef.current === sourceGeneration
      && reviewProjectIdRef.current === sourceProjectId
      && selectedFileRef.current === sourceFile
      && latestResultRef.current === resultToSave
    const saveScope = { result: resultToSave, projectId: sourceProjectId, file: sourceFile }
    saveInFlightRef.current = saveScope
    setSaving(true)
    setError('')
    setNotice('')
    try {
      const scripts = resultToSave.scripts.map(script => ({
        ...script,
        project_id: script.project_id || sourceProjectId,
        folder_id: folderId ?? null,
      }))
      const updateTargets = saveChoices.updateTargets(scripts.length)
      // When every script updates one imported before, the scenarios using
      // those scripts run the new versions; another scenario would duplicate.
      const scenarioKept = Boolean(resultToSave.scenario_draft && updateTargets?.every(Boolean))
      const scenarioLeftOut = withoutScenario && Boolean(resultToSave.scenario_draft) && !scenarioKept
      const response = await api.saveJMeterImport({
        scripts,
        ...(scenarioKept || withoutScenario ? {} : { scenario_draft: resultToSave.scenario_draft }),
        ...(updateTargets ? { update_targets: updateTargets } : {}),
      })
      const savedScripts = withFallbackPersistedScripts(response.scripts, resultToSave.scripts)
      const scenarioText = response.scenario ? ' and scenario draft' : ''
      if (savedScripts.length) {
        publish({
          scripts: savedScripts,
          scenario: response.scenario,
          ...(response.warnings?.length ? { warnings: response.warnings } : {}),
          ...(response.script_warnings ? { scriptWarnings: response.script_warnings } : {}),
          ...(!requestIsCurrent() ? { stayInImportReview: true } : {}),
        })
      }
      if (!requestIsCurrent()) return
      setNotice(`Saved ${response.count || resultToSave.scripts.length} script${resultToSave.scripts.length === 1 ? '' : 's'}${scenarioText} to the library.${scenarioKept ? ' No new scenario was created: every script updated one imported before.' : ''}${scenarioLeftOut ? ' The scenario draft was not saved: create the scenario from these scripts once they are resolved.' : ''}`)
    } catch (error: unknown) {
      if (requestIsCurrent() && error instanceof ApiError && error.code === 'import_scenario_scripts_blocked') {
        setScenarioRefused({ result: resultToSave, destination })
      }
      if (requestIsCurrent()) setError(getErrorMessage(error, 'Failed to save converted scripts'))
    } finally {
      if (saveInFlightRef.current === saveScope) {
        saveInFlightRef.current = null
        setSaving(false)
      }
    }
  }

  const handleEditConverted = () => {
    const currentResult = latestResultRef.current
    const currentScript = getPrimaryScript(currentResult)
    if (!currentScript) return
    if (credentialPreservingImportDraftRequiresSave(
      currentResult,
      currentScript,
      currentResult?.secret_binding_requirements,
    )) {
      if (!onImported) {
        setError('Save this credential-preserving import before opening it in the Visual Editor.')
        return
      }
      void handleSaveConverted('editor')
      return
    }
    onEdit?.(currentScript)
  }

  const applyScenarioRuntimeRule = (scenarioDraft: NonNullable<ImportResult['scenario_draft']>) => {
    setResult(previous => previous ? { ...previous, scenario_draft: scenarioDraft } : previous)
    setNotice('Runtime settings were updated. Existing review findings remain until server-side revalidation resolves them.')
  }

  // The timestamp policy is a conversion option: it lives in the source panel,
  // which is collapsed while a review is shown, and applies on the next inspection.
  const openTimestampPolicy = () => {
    if (sourceOptionsRef.current) sourceOptionsRef.current.open = true
    timestampPolicyRef.current?.scrollIntoView?.({ block: 'center', behavior: 'smooth' })
    timestampPolicyRef.current?.focus()
  }
  const openBatchRepair = (type: string, group: number) => {
    // The request names the revision it opens: a later revision (an applied
    // repair, a new inspection) remounts the form without reopening it.
    const revision = result?.batch?.revision || ''
    setBatchRepairRequest(previous => ({ type, group, revision, nonce: (previous?.nonce || 0) + 1 }))
  }
  // A batch review has no Credentials tab: its credential gates clear through
  // the batch repairs, so credential links open the first one still blocking.
  const openCredentialRepair = () => {
    const gate = result?.diagnostics?.find(item => item.severity === 'blocker' && (JMETER_CREDENTIAL_GATE_CODES as readonly string[]).includes(item.code || ''))
    if (gate?.code === 'jmeter_kafka_oauth_credentials_required') openBatchRepair('bind_kafka_credentials', jmeterScriptIndex(gate.location || gate.source_ref))
    else if (gate) openBatchRepair('bind_eventhubs_credentials', jmeterScriptIndex(gate.location || gate.source_ref))
    else openBatchRepair('', 0)
  }

  const migratedSecrets = migratedBatchSecrets && migratedBatchSecrets.batchId === result?.batch?.id ? migratedBatchSecrets.secrets : []
  const migratedSecretNames = Object.fromEntries(migratedSecrets.map(secret => [batchSecretKey(secret.script_index, secret.path), secret.secret_name]))

  // Drops the review's source-secret offer once the server used it up: the
  // lifecycle settles it without a discard call that could only 404.
  const dropSourceSecretSession = (sessionId: string, consumed: boolean) => {
    if (consumed) sourceSecretSessions.settle('review', reviewProjectIdRef.current, sessionId)
    else sourceSecretSessions.clear('review')
    setResult(previous => {
      if (!previous || previous.source_secret_session_id !== sessionId) return previous
      const next = { ...previous, source_secret_session_id: undefined, source_secret_session_expires_at: undefined, source_secret_migration_allowed: false }
      latestResultRef.current = next
      return next
    })
  }

  const handleBatchSecretsMigrated = (sessionId: string, migrated: MigratedBatchSecret[], failureMessage?: string) => {
    const batchId = latestResultRef.current?.batch?.id
    if (latestResultRef.current?.source_secret_session_id !== sessionId || !batchId) {
      // A newer review replaced this one while the request was in flight; the
      // values are in Project Secrets, but this review no longer owns them.
      sourceSecretSessions.settle('review', reviewProjectIdRef.current, sessionId)
      return
    }
    const migratedKeys = new Set(migrated.map(secret => batchSecretKey(secret.script_index, secret.path)))
    dropSourceSecretSession(sessionId, true)
    setResult(previous => {
      if (!previous) return previous
      const next = { ...previous, secret_binding_requirements: (previous.secret_binding_requirements || []).map(requirement => migratedKeys.has(batchSecretKey(requirement.script_index ?? 0, requirement.path)) ? { ...requirement, source_value_available: false } : requirement) }
      latestResultRef.current = next
      return next
    })
    setMigratedBatchSecrets(current => ({
      batchId,
      secrets: [...(current?.batchId === batchId ? current.secrets.filter(secret => !migratedKeys.has(batchSecretKey(secret.script_index, secret.path))) : []), ...migrated],
    }))
    const names = Array.from(new Set(migrated.map(secret => secret.secret_name)))
    setError(failureMessage || '')
    setNotice(`Migrated the recorded value${migrated.length === 1 ? '' : 's'} into Project Secrets as ${names.join(', ')}. Bind each script to its secret with the batch repairs; the names are filled in.`)
  }

  const handleBatchSecretSessionEnded = (sessionId: string, consumed: boolean, message: string) => {
    if (latestResultRef.current?.source_secret_session_id !== sessionId) return
    dropSourceSecretSession(sessionId, consumed)
    setError(message)
  }

  const handleBatchRepairApplied = (updated: JMeterBatchRepairResponse) => {
    if (latestResultRef.current?.batch?.id !== updated.batch.id) {
      // A newer inspection replaced the batch while the apply was in flight:
      // its replacement session belongs to no review shown here.
      if (updated.source_secret_session_id) sourceSecretSessions.discardUnaccepted(reviewProjectIdRef.current, updated.source_secret_session_id)
      return
    }
    advanceReviewGeneration()
    // An applied repair consumes the source-secret session the import offered
    // and returns its replacement, or "" once the offer is gone. Absent, the
    // import offered none and nothing changes.
    const previousSessionId = latestResultRef.current?.source_secret_session_id
    const sessionReplaced = updated.source_secret_session_id !== undefined
    const nextSessionId = sessionReplaced && updated.source_secret_migration_allowed !== false ? updated.source_secret_session_id || '' : ''
    if (sessionReplaced) {
      if (previousSessionId) sourceSecretSessions.settle('review', reviewProjectIdRef.current, previousSessionId)
      if (nextSessionId) sourceSecretSessions.replace('review', reviewProjectIdRef.current, nextSessionId)
      else if (updated.source_secret_session_id) {
        // A replacement the response says cannot migrate is never offered.
        sourceSecretSessions.discardUnaccepted(reviewProjectIdRef.current, updated.source_secret_session_id)
      }
    }
    setResult(previous => {
      if (!previous) return previous
      const next = {
        ...previous, diagnostics: updated.diagnostics, review_summary: updated.review_summary, warnings: updated.warnings || [], unsupported_elements: updated.unsupported_elements || [], preflight: updated.preflight, batch: updated.batch, scripts: updated.scripts, script: updated.scripts[0], scenario_draft: updated.scenario_draft, secret_binding_requirements: updated.secret_binding_requirements || [], repair_suggestions: updated.repair_suggestions || [],
        ...(sessionReplaced ? nextSessionId
          ? { source_secret_session_id: nextSessionId, source_secret_session_expires_at: updated.source_secret_session_expires_at, source_secret_migration_allowed: true }
          : { source_secret_session_id: undefined, source_secret_session_expires_at: undefined, source_secret_migration_allowed: false } : {}),
      }
      latestResultRef.current = next
      return next
    })
    setNotice('The complete import was updated. Remaining replay blockers are still enforced.')
  }

  const handleSecretBindingsApply = async (bindings: SecretBindingSelection[]) => {
    if (!result) return
    const sourceGeneration = reviewGenerationRef.current
    const sourceProjectId = reviewProjectIdRef.current
    const requestIsCurrent = () => reviewGenerationRef.current === sourceGeneration && reviewProjectIdRef.current === sourceProjectId
    const assertCurrent = () => {
      if (!requestIsCurrent()) throw new Error('The import result changed while credentials were being prepared. Review the current draft and try again.')
    }
    let resolvedResult = result
    for (let scriptIndex = 0; scriptIndex < resolvedResult.scripts.length; scriptIndex += 1) {
      const script = resolvedResult.scripts[scriptIndex]
      const requirements = secretBindingRequirementsForScript(resolvedResult.secret_binding_requirements, scriptIndex, script)
      const requirementIDs = new Set(requirements.map(requirement => requirement.id))
      const scriptBindings = bindings
        .filter(binding => (
          typeof binding.script_index === 'number'
            ? binding.script_index === scriptIndex
            : requirementIDs.has(binding.requirement_id)
        ))
        .map(({ requirement_id, secret_name }) => ({ requirement_id, secret_name }))
      if (scriptBindings.length === 0) continue
      try {
        assertCurrent()
        const resolved = await api.applySecretBindings({
          script,
          script_index: scriptIndex,
          bindings: scriptBindings,
        })
        assertCurrent()
        resolvedResult = {
          ...resolvedResult,
          scripts: resolvedResult.scripts.map((entry, index) => index === scriptIndex ? resolved.script : entry),
          script: scriptIndex === 0 ? resolved.script : resolvedResult.script,
          ...(resolvedResult.scripts.length === 1
            ? { import_draft_expires_at: resolved.import_draft_expires_at }
            : {}),
          secret_binding_requirements: replaceSecretBindingRequirementsForScript(
            resolvedResult.secret_binding_requirements,
            scriptIndex,
            script,
            resolved.secret_binding_requirements,
          ),
        }
      } catch (error: unknown) {
        if (!requestIsCurrent()) throw error
        const refreshed = refreshedSecretBindingRequirements(error)
        if (refreshed) {
          resolvedResult = {
            ...resolvedResult,
            secret_binding_requirements: replaceSecretBindingRequirementsForScript(
              resolvedResult.secret_binding_requirements,
              scriptIndex,
              script,
              refreshed,
            ),
          }
          latestResultRef.current = resolvedResult
          setResult(resolvedResult)
        }
        throw error
      }
    }
    assertCurrent()
    latestResultRef.current = resolvedResult
    setResult(resolvedResult)
  }

  const conversionDetailsFacts = result ? [
    { label: 'Actions', value: result.stats.converted_actions },
    { label: 'Converted Samplers', value: result.stats.samplers },
    { label: 'Total Samplers', value: result.stats.total_samplers ?? result.stats.samplers },
    { label: 'Skipped Samplers', value: result.stats.skipped_samplers ?? 0 },
    { label: 'Thread Groups', value: result.stats.thread_groups },
    { label: 'CSV Sources', value: result.stats.csv_sources },
    // A newer server counts generated parameters in variables too.
    { label: 'Declared variables', value: Math.max(0, result.stats.variables - (result.stats.generated_parameters ?? 0)), detail: 'User Defined Variables and arguments in the source' },
    { label: 'Generated parameters', value: result.stats.generated_parameters ?? generatedParameterCount(resultScripts), detail: 'Counters, random values and timestamps converted to script parameters' },
    { label: 'Assertions', value: result.stats.assertions },
    { label: 'Unsupported', value: result.stats.unsupported },
  ] : []

  return (
    <div className={`lr-import${offloadToRail && result ? ' lr-import-hosted' : ''}`}>
      <ImportSaveConfirmation
        recentName={savedResult?.scripts.length ? importScenarioName(file?.name, savedResult.scripts) : undefined}
        result={savedResult}
        onImportMore={() => { importScenario.reset(); handleBrowse() }}
        onOpen={openSaved}
        disabled={sourceMutationLocked}
        onCreateScenario={importScenario.available && savedResult?.scripts.length
          ? () => void importScenario.create(
            importScenarioName(file?.name, savedResult.scripts),
            savedResult.scripts,
            // The save left the source's scenario draft out (its scripts need
            // review first): the scenario starts from the thread-group load.
            jmeterScenarioPopulation(result?.scenario_draft, result?.scripts || []),
          )
          : undefined}
        scenarioBusy={importScenario.busy}
        scenarioError={savedResult ? importScenario.errorFor(savedResult.scripts) : ''}
      />
      <div className="lr-import-header">
        <div>
          <h2 className={hasTopbar ? 'sr-only' : undefined}>{importSourceName('jmeter')}</h2>
          {(!offloadToRail || !result) && (
            <p className="lr-subtitle">
              Upload a <code>.jmx</code> plan, a ZIP containing multiple JMX plans, or a LoadRunner Enterprise JMeter <code>.usz</code> and convert their thread groups into APEX Load reusable scripts. The importer preserves variables, CSV data sources, headers, timers, and review notes where possible.
            </p>
          )}
        </div>
        {onClose && <button type="button" className="btn btn-secondary" onClick={() => {
          invalidateReview()
          onClose()
        }}>Back</button>}
      </div>


      {(!offloadToRail || !result) && (
        <ImportWorkflowGuide stage={savedResult ? 'saved' : result ? 'review' : 'source'} />
      )}
      <details ref={sourceOptionsRef} className="import-source-setup" open={!result}><summary>Source & conversion options — changing these requires a new review</summary>
      <div
        ref={dropzoneRef}
        className={`lr-dropzone ${ingestHostClass} ${dragOver ? 'drag-over' : ''} ${file ? 'has-file' : ''}`}
        style={desktop ? ({ '--wails-drop-target': 'drop' } as CSSProperties) : undefined}
        onDragOver={event => { event.preventDefault(); if (!sourceMutationLocked) setDragOver(true) }}
        onDragLeave={event => {
          if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return
          setDragOver(false)
        }}
        onDrop={handleDrop}
      >
        <DropIngestOverlay phase={ingestPhase} label={ingestLabel} />
        <input ref={fileRef} type="file" accept=".jmx,.JMX,.xml,.XML,.zip,.ZIP,.usz,.USZ,application/zip" disabled={sourceMutationLocked} onClick={event => event.stopPropagation()} onChange={event => { acceptFile(event.target.files?.[0]); event.target.value = '' }} hidden />
        {file ? (
          <div className="lr-file-info">
            <button
              type="button"
              className="lr-file-info-trigger"
              disabled={sourceMutationLocked}
              aria-label={`Selected JMeter plan ${file.name}. Choose another file`}
              onClick={handleBrowse}
            >
              <svg width="32" height="32" viewBox="0 0 24 24" fill="none" stroke="var(--success)" strokeWidth="2" aria-hidden="true"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/></svg>
              <div>
                <span className="lr-filename">{file.name}</span>
                <span className="lr-filesize">{formatBytes(file.size)}</span>
              </div>
            </button>
            <button type="button" className="btn btn-sm btn-ghost" disabled={sourceMutationLocked} onClick={() => { invalidateReview(); failIngest(); setError(''); setFile(null); if (fileRef.current) fileRef.current.value = '' }}>Change</button>
          </div>
        ) : (
          <div className="lr-drop-content">
            <button
              type="button"
              className="lr-dropzone-empty-trigger"
              disabled={sourceMutationLocked}
              onClick={handleBrowse}
            >
              <svg width="48" height="48" viewBox="0 0 24 24" fill="none" stroke="var(--text-muted)" strokeWidth="1.5" aria-hidden="true"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="17 8 12 3 7 8"/><line x1="12" y1="3" x2="12" y2="15"/></svg>
              <p>Drop a JMeter <code>.jmx</code> file, a multi-plan <code>.zip</code> archive, or a JMeter <code>.usz</code> here</p>
              <span className="lr-drop-hint">or click to browse</span>
            </button>
          </div>
        )}
      </div>

      <div className="lr-options">
        <h3 className="lr-section-title">Conversion options</h3>
        <div className="lr-options-grid">
          <label data-help-topic="import.script_name"><span>Script Name Override</span>
            <input value={options.name} disabled={sourceMutationLocked} onChange={event => { invalidateReview(); setOptions(prev => ({ ...prev, name: event.target.value })) }} placeholder="Default: thread group name" />
          </label>
          <label data-help-topic="import.base_url"><span>Base URL Override</span>
            <input value={options.base_url} disabled={sourceMutationLocked} onChange={event => { invalidateReview(); setOptions(prev => ({ ...prev, base_url: event.target.value })) }} placeholder="Default: HTTP Request Defaults or first sampler" />
          </label>
          <label data-help-topic="import.jmeter_timestamp"><span>Timestamp policy</span>
            <select ref={timestampPolicyRef} aria-label="Timestamp policy" aria-describedby={timestampPolicyHint ? 'jmeter-timestamp-policy-hint' : undefined} value={options.time_mode} disabled={sourceMutationLocked} onChange={event => { invalidateReview(); setOptions(prev => ({ ...prev, time_mode: event.target.value })) }}>
              <option value="">Require review for ambiguous timestamps</option>
              <option value="utc">Normalize to UTC with milliseconds</option>
              <option value="source">Preserve wall clock and acknowledge literal Z suffix</option>
            </select>
            {timestampPolicyHint && <small id="jmeter-timestamp-policy-hint" role="status">{timestampPolicyHint}</small>}
          </label>
          {options.time_mode === 'source' && <label><span>Source timezone (IANA)</span><input aria-label="Source timezone" value={options.timezone} placeholder="America/New_York" disabled={sourceMutationLocked} onChange={event => { invalidateReview(); setOptions(prev => ({ ...prev, timezone: event.target.value })) }} /></label>}
          <label className="lr-checkbox">
            <input type="checkbox" checked={options.include_assertions} disabled={sourceMutationLocked} onChange={event => { invalidateReview(); setOptions(prev => ({ ...prev, include_assertions: event.target.checked })) }} />
            <span>Add default status_code assertions</span>
          </label>
          <label className="lr-checkbox">
            <input type="checkbox" checked={options.scenario_draft} disabled={sourceMutationLocked} onChange={event => { invalidateReview(); setOptions(prev => ({ ...prev, scenario_draft: event.target.checked })) }} />
            <span>Generate scenario draft from thread groups</span>
          </label>
        </div>
      </div>

      <div className="settings-notice">
        HTTP plans convert most completely. Homogeneous JDBC, FTP, and TCP thread groups now convert into native database/network scripts, safe JSR223/BeanShell statements are translated, and anything that needs a provider/adapter (such as JMS) or manual review is classified rather than dropped.
      </div>

      {(unresolvedVariables.length > 0 || Object.keys(options.variable_bindings).length > 0) && <div className="settings-notice">
        <datalist id="jmeter-declared-variables">{declaredVariables.map(name => <option key={name} value={name}>{name}</option>)}</datalist><h4>Variable name repairs</h4><p>Declared source names: {declaredVariables.join(', ') || 'none'}. Select each binding explicitly, then inspect again to regenerate the server-validated draft. Masked values still require a usable secret binding.</p>
        {[...new Set([...unresolvedVariables, ...Object.keys(options.variable_bindings)])].map(name => <label key={name}><span>Unresolved reference: {name}</span><input list="jmeter-declared-variables" placeholder="Declared name or {{secret.NAME}}" aria-label={`Bind ${name}`} value={options.variable_bindings[name] || ''} disabled={sourceMutationLocked} onChange={event => { invalidateReview(); setOptions(prev => ({ ...prev, variable_bindings: { ...prev.variable_bindings, [name]: event.target.value } })) }} />{options.variable_bindings[name] && <p>Before: {'${' + name + '}'} → After: {options.variable_bindings[name].startsWith('{{secret.') ? options.variable_bindings[name] : '${' + options.variable_bindings[name] + '}'}</p>}</label>)}
      </div>}
      <div className="import-workflow-actions">
        <details><summary>Advanced validation only</summary>        <button className="btn btn-secondary btn-lg" onClick={handleValidate} disabled={!file || workingMode !== null || saving}>
          {workingMode === 'validate' ? <><span className="spinner" /> Validating…</> : 'Validate Only'}
        </button></details>
        <button className="btn btn-primary btn-lg" onClick={handleImport} disabled={!file || workingMode !== null || saving}>
          {workingMode === 'convert' ? <><span className="spinner" /> Converting…</> : 'Inspect & review'}
        </button>
      </div>

      </details>
      {error && <div className="lr-error" role="alert">{error}</div>}
      {result && scenarioRefused?.result === result && !savedResult && (
        <div className="lr-error-actions">
          <button type="button" className="btn btn-secondary" disabled={saving} onClick={() => void handleSaveConverted(scenarioRefused.destination, true)}>
            Save the scripts without the scenario
          </button>
        </div>
      )}
      {notice && <div className="settings-notice">{notice}</div>}

      {result && (
        <div className="lr-result">
          {result.batch && !savedResult && <JMeterBatchSecretMigration
            key={`${result.batch.id}:${result.source_secret_session_id || ''}`}
            result={result}
            projectId={projectId || result.scripts[0]?.project_id || ''}
            migrated={migratedSecrets}
            disabled={operationBusy}
            onBusyChange={busy => setCredentialBusy(`migration:${result.batch?.id}:${result.batch?.revision}`, busy)}
            onMigrated={handleBatchSecretsMigrated}
            onSessionEnded={handleBatchSecretSessionEnded}
            onBind={openBatchRepair}
          />}
          {result.batch && <JMeterBatchRepairs key={result.batch.revision} result={result} request={batchRepairRequest} projectId={projectId || result.scripts[0]?.project_id || ''} disabled={operationBusy || Boolean(savedResult)} onBusyChange={busy => setCredentialBusy(`repair:${result.batch?.id}:${result.batch?.revision}`, busy)} migratedSecretNames={migratedSecretNames} onApplied={handleBatchRepairApplied} />}

          <ScriptImportReview
            tabbed
            existingScripts={{ choices: saveChoices, labels: resultScripts.map(script => script.name) }}
            onSettingsBusyChange={setSettingsEditing}
            onSettingsApplied={updated => handleParameterizationApplied(0)(updated.script, [], [], updated.import_draft_expires_at, updated.secret_binding_requirements || [])}
            onSettingsScriptApplied={updated => handleParameterizationApplied(safeSettingsScriptIndex)(updated.script, [], [], updated.import_draft_expires_at, updated.secret_binding_requirements || [])}
            settingsDisabled={Boolean(savedResult) || Boolean(result.batch)}
            settingsDisabledReason={result.batch && !savedResult ? 'A batch import keeps its generated scripts on the server, so runtime settings are not edited here. Save the batch, then edit each script\'s runtime settings in Author.' : undefined}
            settingsScript={settingsScript}
            settingsScriptLabel={settingsScript ? `script ${safeSettingsScriptIndex + 1} of ${resultScripts.length}: ${settingsScript.name}` : undefined}
            settingsIdentity={settingsScript ? String(safeSettingsScriptIndex) : undefined}
            settingsHeader={settingsScript && !showMultiScriptInRail && (
              <nav className="lr-pagination" aria-label="JMeter script runtime settings selector">
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  aria-label="Review runtime settings for previous generated script"
                  disabled={settingsEditing || saving || workingMode !== null || safeSettingsScriptIndex === 0}
                  onClick={() => setSettingsScriptIndex(index => Math.max(0, index - 1))}
                >
                  Show previous script
                </button>
                <span role="status" aria-live="polite">
                  Script {safeSettingsScriptIndex + 1} of {resultScripts.length}: {settingsScript.name}
                </span>
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  aria-label="Review runtime settings for next generated script"
                  disabled={settingsEditing || saving || workingMode !== null || safeSettingsScriptIndex >= resultScripts.length - 1}
                  onClick={() => setSettingsScriptIndex(index => Math.min(resultScripts.length - 1, index + 1))}
                >
                  Show next script
                </button>
              </nav>
            )}
            showCredentials={!result.batch}
            onCredentialSetup={result.batch && !savedResult ? openCredentialRepair : undefined}
            issueAction={issue => jmeterIssueAction(issue, { batch: Boolean(result.batch), saved: Boolean(savedResult), suggestions: result.repair_suggestions, scripts: result.scripts, openTimestampPolicy, openBatchRepair })}
            dataContent={!result.batch && ((!savedResult && Boolean(primaryScript && fileAssetSources(primaryScript).length > 0)) || Boolean(parameterization?.suggestions.length) || extractorSummary.length > 0) ? <>
            {!savedResult && primaryScript && fileAssetSources(primaryScript).length > 0 && (
              <ImportFileAssets
                script={primaryScript}
                disabled={operationBusy || Boolean(savedResult) || Boolean(result.batch)}
                upload={async (source, uploadFile) => {
                  setPendingAssetUploads(count => count + 1)
                  try {
                    const response = await api.uploadImportAsset(importAssetID(primaryScript), uploadFile, {
                      project_id: projectId,
                      name: source.name,
                      content_type: source.content_type || uploadFile.type || undefined,
                    })
                    return response.data_source
                  } finally {
                    setPendingAssetUploads(count => Math.max(0, count - 1))
                  }
                }}
                onUploaded={updatedScript => {
                  handleParameterizationApplied(0)(
                    updatedScript,
                    [],
                    [],
                    result.import_draft_expires_at,
                    undefined,
                  )
                }}
              />
            )}
            {parameterization && parameterization.suggestions.length > 0 && parameterizationScript && (
              <>
                {resultScripts.length > 1 && !showMultiScriptInRail && (
                  <nav className="lr-pagination" aria-label="JMeter script parameterization selector">
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      aria-label="Review parameterization for previous generated script"
                      disabled={saving || workingMode !== null || parameterizationApplying || credentialActionInProgress || safeParameterizationScriptIndex === 0}
                      onClick={() => setParameterizationScriptIndex(index => Math.max(0, index - 1))}
                    >
                      Previous script
                    </button>
                    <span role="status" aria-live="polite">
                      Script {safeParameterizationScriptIndex + 1} of {resultScripts.length}: {parameterizationScript.name}
                    </span>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      aria-label="Review parameterization for next generated script"
                      disabled={saving || workingMode !== null || parameterizationApplying || credentialActionInProgress || safeParameterizationScriptIndex >= resultScripts.length - 1}
                      onClick={() => setParameterizationScriptIndex(index => Math.min(resultScripts.length - 1, index + 1))}
                    >
                      Next script
                    </button>
                  </nav>
                )}
                <ParameterizationReview
                  key={`paramize-${safeParameterizationScriptIndex}-${parameterizationScript.name}`}
                  parameterization={parameterization}
                  script={parameterizationScript}
                  scriptName={parameterizationScript.name}
                  reviewGeneration={reviewScope}
                  disabled={saving || workingMode !== null || parameterizationApplying || credentialActionInProgress}
                  onApplyingChange={applying => setParameterizationApplyingByScript(current => ({ ...current, [safeParameterizationScriptIndex]: applying }))}
                  onApplied={handleParameterizationApplied(safeParameterizationScriptIndex)}
                />
              </>
            )}

            {extractorSummary.length > 0 && (
              <div className="lr-warnings">
                <h4>Captured Variables ({extractorSummary.length})</h4>
                {extractorSummary.length > JMETER_EXTRACTOR_PAGE_SIZE && (
                  <nav className="lr-pagination" aria-label="Captured variable pages">
                    <button type="button" className="btn btn-secondary btn-sm" disabled={safeExtractorPage === 0} onClick={() => setExtractorPage(page => Math.max(0, page - 1))}>Previous variables</button>
                    <span role="status" aria-live="polite">Showing {extractorPageStart + 1}–{Math.min(extractorPageStart + JMETER_EXTRACTOR_PAGE_SIZE, extractorSummary.length)} of {extractorSummary.length}</span>
                    <button type="button" className="btn btn-secondary btn-sm" disabled={safeExtractorPage >= extractorPageCount - 1} onClick={() => setExtractorPage(page => Math.min(extractorPageCount - 1, page + 1))}>Next variables</button>
                  </nav>
                )}
                <ul>
                  {visibleExtractors.map((extractor, index) => (
                    <li key={`${extractor.scriptName}-${extractor.actionName}-${extractor.extractorName}-${extractorPageStart + index}`}>
                      <strong>{extractor.extractorName}</strong> via {extractor.extractorType} from {extractor.actionName} in {extractor.scriptName}
                    </li>
                  ))}
                </ul>
              </div>
            )}

            </> : undefined}
            runtimeContent={<JMeterScenarioRuntimeEditor scenario={result.scenario_draft} onApply={applyScenarioRuntimeRule} disabled={operationBusy || Boolean(savedResult) || Boolean(result.batch)} />}
            title={reviewMode === 'validation' ? 'Validation Review' : 'Conversion review'}
            reviewGeneration={reviewScope}
            subtitle={savedResult ? 'Saved to the script library. Open a saved script above or import more files.' : reviewMode === 'validation'
              ? 'This preview came from the dry-run validator. You can still save the reviewed assets if the output looks correct.'
              : 'This preview came from the converter and is ready for final review before saving.'}
            script={activeReviewedScript || fallbackPrimaryScript}
            previewData={{ scripts: result.scripts, scenario_draft: result.scenario_draft, summary: result.summary }}
            extraReferenceContent={offloadToRail ? <ImportConversionDetails facts={conversionDetailsFacts} /> : undefined}
            extraReferenceKey={offloadToRail ? conversionDetailsFacts.map(fact => `${fact.label}:${fact.value}`).join('|') : undefined}
            warnings={result.warnings}
            warningsTitle={`Conversion Warnings (${result.warnings.length})`}
            unsupportedElements={result.unsupported_elements}
            diagnostics={reviewDiagnostics}
            reviewSummary={result.review_summary}
            reviewSections={result.review_sections}
            secretBindingRequirements={result.secret_binding_requirements}
            onSecretBindingsApply={handleSecretBindingsApply}
            sharedValues={result.batch ? undefined : result.shared_values}
            sharedValueScripts={result.scripts}
            onSharedValuesApplied={handleSharedValuesApplied}
            projectId={projectId}
            sourceSecretSessionId={result.source_secret_session_id}
            sourceSecretSessionExpiresAt={result.source_secret_session_expires_at}
            sourceSecretMigrationAllowed={result.source_secret_migration_allowed}
            importDraftExpiresAt={result.import_draft_expires_at}
            credentialReviewRef={credentialReviewRef}
            saving={saving}
            reviewBusy={parameterizationApplying || pendingAssetUploads > 0}
            onReviewBusyChange={setCredentialActionInProgress}
            saveDisabled={Boolean(savedResult)}
            saveDisabledReason={savedResult ? 'These scripts are already saved. Open them above or import more files.' : undefined}
            saveLabel={savedResult ? 'Saved to script library' : `Save ${result.scripts.length} draft${result.scripts.length === 1 ? '' : 's'}`}
            onSave={handleSaveConverted}
            onEdit={onEdit && primaryScript && result.scripts.length === 1 && !savedResult ? handleEditConverted : undefined}
            editLabel={editRequiresCredentialPreservingSave ? 'Save and open in Visual Editor' : 'Open draft in Visual Editor'}
            previewTitle="Import preview"
            previewAside={sourceReview ? <SourceMappingReview sourceReview={sourceReview} script={primaryScript} projectId={projectId} title="Source Comparison" /> : undefined}
          >


            {result.assumptions.length > 0 && (
              <div className="lr-warnings">
                <h4>Assumptions</h4>
                <ul>{result.assumptions.map((item: string, index: number) => <li key={index}>{item}</li>)}</ul>
              </div>
            )}

            <div className="lr-preserved">
              <div className="lr-preserved-header">
                <h4>Generated Assets</h4>
                <span>{result.summary?.file_name || file?.name}</span>
              </div>
              {resultScripts.length > JMETER_ASSET_PAGE_SIZE && (
                <nav className="lr-pagination" aria-label="Generated JMeter asset pages">
                  <button type="button" className="btn btn-secondary btn-sm" disabled={safeAssetPage === 0} onClick={() => setAssetPage(page => Math.max(0, page - 1))}>Previous assets</button>
                  <span role="status" aria-live="polite">Showing {assetPageStart + 1}–{Math.min(assetPageStart + JMETER_ASSET_PAGE_SIZE, resultScripts.length)} of {resultScripts.length}</span>
                  <button type="button" className="btn btn-secondary btn-sm" disabled={safeAssetPage >= assetPageCount - 1} onClick={() => setAssetPage(page => Math.min(assetPageCount - 1, page + 1))}>Next assets</button>
                </nav>
              )}
              <div className="lr-preserved-grid">
                {visibleAssets.map((script: ScriptDefinition, scriptIndex) => (
                  <div className="lr-preserved-card" key={`${assetPageStart + scriptIndex}-${script.name}`}>
                    <span className="lr-preserved-label">Script</span>
                    <strong>{script.name}</strong>
                    <small>{script.actions?.length || 0} actions / {script.data_sources?.length || 0} data sources / {script.actions?.reduce((count, action) => count + (action.extractors?.length || 0), 0) || 0} extractors</small>
                    <JMeterSourceComments comment={jmeterSourceComments(script)} />
                  </div>
                ))}
                {result.scenario_draft && (
                  <div className="lr-preserved-card">
                    <span className="lr-preserved-label">Scenario draft</span>
                    {/* Named after the source's Test Plan. */}
                    <strong>{result.scenario_draft.name || 'Scenario draft'}</strong>
                    <small>{countLabel(result.scenario_draft.groups?.length || 0, 'group')} · {result.scenario_draft.termination_mode === 'iterations' ? 'Iteration completion' : result.scenario_draft.duration || 'Duration not set'}</small>
                    <JMeterSourceComments comment={jmeterSourceComments(result.scenario_draft)} label="Test Plan comments" />
                    {saveChoices.updateTargets(resultScripts.length)?.every(Boolean) && (
                      <small>Not saved: every script updates one imported before, so the scenarios that use them run the new versions. Choose Create a copy for a script to save this scenario too.</small>
                    )}
                  </div>
                )}
              </div>
            </div>
            <ImportRepairSuggestions
              suggestions={result.repair_suggestions?.map(suggestion => jmeterSuggestionInFormWords(suggestion, { batch: Boolean(result.batch), saved: Boolean(savedResult) }))}
              disabled={operationBusy}
              actionFor={suggestion => {
                const target = jmeterSuggestionTarget(suggestion, result.scripts)
                if (target?.kind === 'timestamp_policy') return { label: 'Choose a timestamp policy', run: openTimestampPolicy }
                if (target?.kind === 'batch_repair' && result.batch && !savedResult) return { label: jmeterBatchRepairLabel(target.type), run: () => openBatchRepair(target.type, target.group) }
                return undefined
              }}
              scopeFor={suggestion => suggestion.source_group_id && result.scripts.length > 1 ? result.scripts[jmeterSourceGroupIndex(result.scripts, suggestion.source_group_id)]?.name : undefined}
            />
            <JMeterMessagingPreview result={result} />
            {(!offloadToRail || !railHost.reviewPanelVisible) && <ImportConversionDetails facts={conversionDetailsFacts} />}
          </ScriptImportReview>
        </div>
      )}
    </div>
  )
}
