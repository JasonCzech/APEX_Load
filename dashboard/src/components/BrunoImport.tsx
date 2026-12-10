import ImportIssueSeverityTag from './ImportIssueSeverityTag';
import { importSourceName } from '../appTopbar';
import { importReviewExpiresText } from './protectedImportSession';
import ImportWorkflowGuide from './ImportWorkflowGuide';
import ImportSaveConfirmation from './ImportSaveConfirmation';
import ImportReviewTabs, { type ImportReviewTab } from './ImportReviewTabs';
import DialogLayer from './ux/DialogLayer';
import { useInfiniteScrollTrigger } from './ux/useInfiniteScrollTrigger';
import { useHasTopbarContributionProvider } from '../hooks/TopbarContributionProvider';
import './ux/WorkspaceDataTable.css';
import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties } from 'react';
import { useUnsavedWorkGuard } from '../hooks/NavigationGuardProvider';
import { dialogBackdropProps } from './dialogBackdropProps';
import { type Folder, type StoredScript } from '../types';
import { type ScriptDefinition } from '../types/scripts';
import { type BrunoCollectionItem, type BrunoInspectResponse, type BrunoNativeDiagnostic, type BrunoNativeScriptCandidate, type BrunoSecretRequirement, type BrunoSupportMatrixResponse, type CommitBrunoImportResponse, type CommitBrunoNativeBatchResponse, type SecretBindingRequirement, type SecretBindingSelection, } from '../types/scriptImports';
import { useApi } from '../hooks/useApi';
import { ApiError } from '../hooks/apiClient';
import { useModalDialog } from '../hooks/useModalDialog';
import { canCreateScriptFolders } from '../utils/authAccessUtils';
import { getErrorMessage } from '../utils/errorUtils';
import SourceCodeViewer from './SourceCodeViewer';
import SecretBindingReview, { type PreparedSecretBindings, type RequirementDestinationState, type SecretBindingReviewHandle, } from './SecretBindingReview';
import BrunoDataReview from './BrunoDataReview';
import { brunoMissingVariables, brunoCandidateNeedsSecrets, brunoInputBindingComplete, suggestedInputSecretName, unusedSecretName, type BrunoInputBinding } from './brunoReviewState';
import { formatBytes } from './settingsPageFormatters';
import { countLabel } from '../utils/numberFormat';
import { type ImportedSaveResult } from './useScriptsAuthoringState';
import { formatSourceSecretSessionFailure, getSourceSecretSessionFailureMetadata, } from './sourceSecretSession';
import { brunoDestinationFolderOptions } from './brunoFolderOptions';
import { nativeReviewGuidance } from './brunoNativeReviewGuidance';
import { brunoSecretPresentation } from './brunoSecretPresentation';
import { aggregateBrunoSecretRequirements } from './brunoSecretRequirements';
import { importFileLogicalPath } from '../importLogicalPath';
import { importJunkReason } from '../utils/importJunkFiles';
import SharedAssetsDialog from './SharedAssetsDialog';
import BrunoGeneratedValues from './BrunoGeneratedValues';
import { brunoGeneratedValueGroups, brunoGeneratedValueSelections } from './brunoGeneratedValueGroups';
import { useImportScenario } from './useImportScenario';
import { useImportDestination, useImportDestinationLabel } from './importDestinationContext';
import { isDesktopSurface } from '../desktop/desktopBridge';
import { BRUNO_DROP_ARCHIVE_EXTENSIONS, filesFromDroppedEntries, nativeFileReadErrorMessage } from '../desktop/desktopFiles';
import { useDesktopFileDrop } from '../desktop/useDesktopFileDrop';
import { readDroppedImportSources } from './droppedImportSources';
import DropIngestOverlay from './DropIngestOverlay';
import { describeAccepted, describeWorking, useDropIngestFeedback } from './dropIngestFeedback';
import { ImportSettingsProvider, type SettingChange } from './ImportSettingsContext';
import {
  type ImportCoverageData,
  useImportReviewRailHost,
  usePublishImportCoverage,
  usePublishImportReviewRail,
  usePublishReviewedImportScript,
} from './importRightRailState';
import ImportRuntimeSettingsTable from './ImportRuntimeSettingsTable';
import './BrunoImport.css';
import { importWarningsText } from './importSaveWarnings';
import { validateImportFilesTotalSize } from '../utils/importSizeLimits';
interface Props {
    initialFiles?: File[] | null;
    initialOutputMode?: OutputMode | null;
    projectId?: string;
    folderId?: string | null;
    onFolderChange?: (folderId: string) => void;
    /** The authoring shell renders and owns the only visible destination control. */
    destinationFolderManagedExternally?: boolean;
    onImported?: (result: ImportedSaveResult) => void;
    onEdit?: (script: ScriptDefinition) => void;
    onClose?: () => void;
    onOperationBusyChange?: (busy: boolean) => void;
}
type OutputMode = 'native_requests';
// The shared review tabs, plus two destinations links can ask for: the API
// selection table and the conversion findings on the Review tab.
type BrunoInspectionTab = ImportReviewTab | 'source_apis' | 'import';
type NativeCandidateSortKey = 'sequence' | 'source' | 'script' | 'request' | 'status' | 'details';
// A row an earlier import already saved updates that script as a new version
// unless the operator asks for a copy.
type NativeSaveMode = 'update' | 'copy';
type HeaderRepairChoice = 'trim' | 'remove';
const INVALID_HEADER_FINDING_CODE = 'bruno_invalid_header_value';
type FolderCreationAccess = 'checking' | 'allowed' | 'denied' | 'unavailable';
const FOLDER_CREATION_DENIED_MESSAGE = 'Your current role can import scripts but cannot create project folders. Select an existing script folder, or ask a Project Administrator to create one for this project.';
const NATIVE_CANDIDATE_PAGE_SIZE = 100;
const NATIVE_FINDING_PAGE_SIZE = 100;
const COLLECTION_TREE_PAGE_SIZE = 100;
const MAX_DETAILED_REVIEW_FINDING_BLOCKERS = 10;
const SKIPPED_FILE_REASONS: Record<string, string> = {
    operating_system_file: 'operating-system file',
    version_control_file: 'version-control file',
    ignore_list: 'excluded by an ignore list',
};
function secretNameFromReference(reference: string | undefined): string {
    return /^\{\{secret\.([A-Z0-9_]{1,249})\}\}$/.exec(reference?.trim() ?? '')?.[1] ?? '';
}
// The error statuses a request's own tests expect. A collection whose
// requests expect one is a set of negative tests: a run passes when the
// target answers with that error.
function expectedErrorStatuses(candidate: BrunoNativeScriptCandidate): number[] {
    return candidate.script.actions.flatMap(action => (action.assertions || [])
        .filter(assertion => assertion.type === 'status_code')
        .map(assertion => Number(assertion.expected))
        .filter(status => Number.isInteger(status) && status >= 400));
}
function safeBrunoLogicalPath(file: File): string {
    try {
        return importFileLogicalPath(file);
    }
    catch {
        return (file.webkitRelativePath || file.name || '').replace(/\\/g, '/');
    }
}
function filterUsableBrunoFiles(incoming: File[]): File[] {
    return incoming.filter(file => {
        if (!file || importJunkReason(file.webkitRelativePath || file.name))
            return false;
        try {
            importFileLogicalPath(file);
            return true;
        }
        catch {
            return false;
        }
    });
}
function suggestedBrunoFolderName(files: File[]) {
    if (files.length === 0)
        return 'Imported Bruno APIs';
    const sourcePath = safeBrunoLogicalPath(files[0]);
    const firstSegment = sourcePath.split('/').filter(Boolean)[0] || files[0].name;
    const withoutSuffix = firstSegment
        .replace(/\.bruno\.(?:tar\.gz|tar|zip)$/i, '')
        .replace(/\.(?:tar\.gz|tgz|tar|zip|bru|ya?ml|json)$/i, '');
    const readable = withoutSuffix.replace(/[_-]+/g, ' ').replace(/\s+/g, ' ').trim();
    return readable || 'Imported Bruno APIs';
}
function storedScriptFromDefinition(script: ScriptDefinition): StoredScript {
    return {
        id: script.id || '',
        ref_key: script.ref_key,
        name: script.name,
        protocol: script.protocol,
        version: script.version,
        project_id: script.project_id,
        folder_id: script.folder_id,
        created_at: script.created_at || new Date().toISOString(),
        script,
    };
}
function nativeCandidateIdentityError(candidates: BrunoNativeScriptCandidate[]) {
    const candidateIds = new Set<string>();
    const plannedScriptIds = new Set<string>();
    for (const candidate of candidates) {
        const candidateId = candidate.candidate_id?.trim();
        if (!candidateId)
            return `Native Bruno inspection candidate ${candidate.source_path || '(unknown source)'} is missing candidate_id.`;
        if (candidateIds.has(candidateId))
            return `Native Bruno inspection contains duplicate candidate_id ${candidateId}.`;
        candidateIds.add(candidateId);
        const plannedScriptId = candidate.planned_script_id?.trim();
        if (!plannedScriptId)
            return `Native Bruno inspection candidate ${candidate.source_path || candidateId} is missing planned_script_id.`;
        if (plannedScriptIds.has(plannedScriptId))
            return `Native Bruno inspection contains duplicate planned_script_id ${plannedScriptId}.`;
        plannedScriptIds.add(plannedScriptId);
    }
    return '';
}
function validatedNativeCommitScripts(response: CommitBrunoImportResponse, selectedCandidates: BrunoNativeScriptCandidate[], updateTargets: Record<string, string> = {}) {
    const identityError = nativeCandidateIdentityError(selectedCandidates);
    if (identityError)
        throw new Error(identityError);
    if (!isNativeCommitResponse(response) || !response.batch_id.trim()) {
        throw new Error('Native Bruno commit response is missing batch_id.');
    }
    const receipt = response as unknown as Record<string, unknown>;
    if (!Object.prototype.hasOwnProperty.call(receipt, 'created') ||
        !Object.prototype.hasOwnProperty.call(receipt, 'idempotent_replay') ||
        typeof receipt.created !== 'boolean' ||
        typeof receipt.idempotent_replay !== 'boolean') {
        throw new Error('Native Bruno commit response must include boolean created and idempotent_replay fields.');
    }
    if (receipt.created === receipt.idempotent_replay) {
        throw new Error('Native Bruno commit response must identify exactly one of creation or idempotent replay.');
    }
    if (response._http_status === 201 && !receipt.created) {
        throw new Error('Native Bruno HTTP 201 response must identify a newly created batch.');
    }
    if (response._http_status === 200 && !receipt.idempotent_replay) {
        throw new Error('Native Bruno HTTP 200 response must identify an idempotent replay.');
    }
    if (response._http_status !== 200 && response._http_status !== 201) {
        throw new Error('Native Bruno commit response has an unsupported HTTP status.');
    }
    if (response.scripts.length !== selectedCandidates.length) {
        throw new Error(`Native Bruno commit returned ${response.scripts.length} of ${selectedCandidates.length} selected scripts.`);
    }
    if (response.count !== response.scripts.length) {
        throw new Error('Native Bruno commit response count does not match its scripts.');
    }
    const expectedIds = new Set(selectedCandidates.map(candidate => (updateTargets[candidate.candidate_id] || candidate.planned_script_id || '').trim()));
    const receivedIds = new Set<string>();
    for (const script of response.scripts) {
        const id = script.id?.trim();
        if (!id || receivedIds.has(id) || !expectedIds.has(id)) {
            throw new Error('Native Bruno commit response contains an unknown, duplicate, or missing script identity.');
        }
        receivedIds.add(id);
    }
    return response.scripts.map(storedScriptFromDefinition);
}
function isNativeCommitResponse(response: CommitBrunoImportResponse): response is CommitBrunoNativeBatchResponse {
    return 'batch_id' in response;
}
function nativeFindingID(diagnostic: BrunoNativeDiagnostic) {
    return diagnostic.id || diagnostic.finding_id || '';
}
function nativeCandidateReviewFindings(candidate: BrunoNativeScriptCandidate) {
    const ids = new Set<string>();
    (candidate.diagnostics || []).forEach(diagnostic => {
        if (!diagnostic.acknowledgement_required)
            return;
        const id = nativeFindingID(diagnostic);
        if (id)
            ids.add(id);
    });
    return Array.from(ids).sort();
}
function nativeCandidateMethod(candidate: BrunoNativeScriptCandidate) {
    return candidate.method || candidate.script.actions[0]?.method || candidate.script.actions[0]?.type || 'HTTP';
}
function nativeCandidateTarget(candidate: BrunoNativeScriptCandidate) {
    return candidate.target || candidate.script.actions[0]?.target || candidate.script.config?.base_url || '';
}
function nativeCandidateSortValue(candidate: BrunoNativeScriptCandidate, key: NativeCandidateSortKey) {
    switch (key) {
        case 'sequence':
            return String(candidate.sequence ?? Number.MAX_SAFE_INTEGER);
        case 'source':
            return `${candidate.source_path || ''}\u0000${candidate.sequence ?? Number.MAX_SAFE_INTEGER}`;
        case 'script':
            return candidate.script.name || '';
        case 'request':
            return `${nativeCandidateMethod(candidate)}\u0000${nativeCandidateTarget(candidate)}`;
        case 'status':
            return nativeCandidateReviewFindings(candidate).length > 0
                ? 'review'
                : (candidate.missing_variables || []).length > 0
                    ? 'blocked'
                    : (candidate.secret_requirements || []).length > 0
                        ? 'configure'
                        : (candidate.diagnostics || []).length > 0 ? 'warning' : 'ready';
        case 'details':
            return `${nativeCandidateReviewFindings(candidate).length}\u0000${(candidate.diagnostics || []).length}`;
    }
}
function nativeSecretRequirementNoImportedValueMessage(requirement: BrunoSecretRequirement, destinationSecretName: string): string {
    if (requirement.unresolved_source_variable !== true
        || requirement.source_value_available === true
        || requirement.destination_value_preserved === true
        || requirement.preservation_unavailable_reason !== 'source_value_unavailable')
        return '';
    const sourceReference = requirement.source_variable
        ? ` for {{${requirement.source_variable}}}`
        : '';
    const destinationReference = destinationSecretName
        ? `{{secret.${destinationSecretName}}}`
        : 'a project-secret reference whose name is still required';
    return `No value${sourceReference} was included in the collection, so there is no imported value to preserve. The generated script uses ${destinationReference}; execution requires a configured value for that project secret.`;
}
function BrunoNativeReviewDialog({ candidate, candidateSelected, requirementDestinationState, onSource, onRepair, onEdit, onClose, }: {
    candidate: BrunoNativeScriptCandidate;
    candidateSelected: boolean;
    requirementDestinationState: Readonly<Record<string, RequirementDestinationState>>;
    onSource: () => void;
    onRepair: (tab: BrunoInspectionTab) => void;
    onEdit?: () => void;
    onClose: () => void;
}) {
    const dialogRef = useRef<HTMLElement | null>(null);
    const closeButtonRef = useRef<HTMLButtonElement | null>(null);
    useModalDialog({ dialogRef, initialFocusRef: closeButtonRef, onClose });
    return <DialogLayer><div className="modal-overlay bruno-native-review-overlay" {...dialogBackdropProps(onClose)}>
      <section ref={dialogRef} className="modal-content bruno-native-review-dialog" role="dialog" aria-modal="true" aria-labelledby="bruno-native-review-dialog-title" aria-describedby="bruno-native-review-dialog-source">
        <h2 className="sr-only">{candidateSelected ? 'Review imported script' : 'Preview detected script'}</h2>
        <header className="bruno-native-review-dialog-header">
          <div>
            <h3 id="bruno-native-review-dialog-title">
              {candidateSelected ? 'Review imported script' : 'Preview detected script'}
            </h3>
            <p id="bruno-native-review-dialog-source">{candidate.source_path}</p>
          </div>
          <button ref={closeButtonRef} type="button" className="btn btn-ghost bruno-native-review-dialog-close" aria-label={`Close review for ${candidate.source_path}`} onClick={onClose}>
            ×
          </button>
        </header>
        <div className="bruno-native-review-dialog-body">
          {!candidateSelected && (<div className="bruno-native-review-selection-note" role="status">
              <strong>Preview only — not selected for import.</strong>
              <span>Select this request in the scripts table before relying on credential destination choices.</span>
            </div>)}
          <div className="bruno-native-review-summary" aria-label="Imported request summary">
            <span><small>Method</small><code>{nativeCandidateMethod(candidate)}</code></span>
            <span><small>Target</small><code>{nativeCandidateTarget(candidate)}</code></span>
            {candidate.sequence !== undefined && <span><small>Sequence</small><strong>{candidate.sequence}</strong></span>}
          </div>
          {(candidate.missing_variables || []).length > 0 && (<section className="bruno-native-review-section">
              <h4>Missing variables</h4><button className="btn btn-secondary" type="button" onClick={() => onRepair('data')}>Configure runtime inputs</button>
              <p>{candidate.missing_variables?.join(', ')}</p>
            </section>)}
          {(candidate.secret_requirements || []).length > 0 && (<section className="bruno-native-review-section">
              <h4>Secrets</h4><button className="btn btn-secondary" type="button" onClick={() => onRepair('credentials')}>Configure credentials</button>
              <ul>
                {candidate.secret_requirements?.map(requirement => {
                const presentation = brunoSecretPresentation(requirement);
                const liveDestination = candidateSelected
                    ? requirementDestinationState[requirement.id]
                    : undefined;
                const usesProjectSecret = liveDestination?.usesProjectSecret
                    ?? (requirement.destination_value_preserved !== true);
                const destinationSecretName = liveDestination
                    ? liveDestination.secretName
                    : requirement.suggested_name;
                const noImportedValueMessage = presentation.preservationUnavailableDescription
                    ? ''
                    : nativeSecretRequirementNoImportedValueMessage(requirement, destinationSecretName);
                const currentDestinationGuidance = liveDestination?.guidance || '';
                return (<li key={requirement.id}>
                      <strong>{presentation.label}</strong>
                      {presentation.origin ? (<>
                          <span>Import context: {presentation.context}</span>
                          <span>Runtime purpose: {presentation.purpose}</span>
                        </>) : requirement.context ? <span>{requirement.context}</span> : null}
                      {requirement.source_variable && (<span>Source variable: <code>{`{{${requirement.source_variable}}}`}</code></span>)}
                      {usesProjectSecret ? (<span>
                          {candidateSelected ? 'Project secret reference' : 'Detected project-secret suggestion'}:{' '}
                          <code>{destinationSecretName ? `{{secret.${destinationSecretName}}}` : '{{secret.NAME}}'}</code>
                        </span>) : (<span>
                          Optional project-secret suggestion: <code>{`{{secret.${requirement.suggested_name}}}`}</code>
                        </span>)}
                      {noImportedValueMessage && (<span>{noImportedValueMessage}</span>)}
                      {currentDestinationGuidance && (<span>Current destination: {currentDestinationGuidance}</span>)}
                    </li>);
            })}
              </ul>
            </section>)}
          {(candidate.diagnostics || []).length > 0 && (<section className="bruno-native-review-section bruno-native-diagnostics">
              <h4>Diagnostics</h4><button className="btn btn-secondary" type="button" onClick={() => onRepair('import')}>Review conversion requirements</button>
              <p>Original inspection findings are retained below. The readiness summary and missing-variable list reflect your pending input changes.</p>
              {candidate.diagnostics?.map((diagnostic, index) => (<p key={nativeFindingID(diagnostic) || `${diagnostic.code}-${index}`}>
                  <code>{diagnostic.code || 'finding'}</code> {diagnostic.message}
                </p>))}
            </section>)}
          {(candidate.source_mappings || []).length > 0 && (<section className="bruno-native-review-section">
              <h4>Source mappings</h4><button className="btn btn-secondary" type="button" onClick={onSource}>Inspect sanitized source</button>
              <SourceCodeViewer ariaLabel="Source mappings JSON" className="bruno-native-review-code-viewer" sourcePath="source-mappings.json" value={JSON.stringify(candidate.source_mappings, null, 2)}/>
            </section>)}
          <section className="bruno-native-review-section">
            <h4>APEX Load DSL script</h4>
            <BrunoImportPreviewScript script={candidate.script}/>
          </section>
        </div>
        <footer className="bruno-native-review-dialog-footer">
          <button type="button" className="btn btn-secondary" onClick={onClose}>Close</button>
          {onEdit && (
            <button type="button" className="btn btn-primary" onClick={() => { onClose(); onEdit(); }}>
              Open in Visual Editor
            </button>
          )}
        </footer>
      </section>
    </div></DialogLayer>;
}
function BrunoNativeSourceDialog({ candidate, importSessionId, projectId, loadSource, onClose, }: {
    candidate: BrunoNativeScriptCandidate;
    importSessionId: string;
    projectId: string;
    loadSource: (importSessionId: string, projectId: string, sourcePath: string) => Promise<string>;
    onClose: () => void;
}) {
    const dialogRef = useRef<HTMLElement | null>(null);
    const closeButtonRef = useRef<HTMLButtonElement | null>(null);
    const [source, setSource] = useState<string | null>(null);
    const [error, setError] = useState('');
    useModalDialog({ dialogRef, initialFocusRef: closeButtonRef, onClose });
    useEffect(() => {
        let cancelled = false;
        setSource(null);
        setError('');
        void loadSource(importSessionId, projectId, candidate.source_path).then(content => {
            if (!cancelled)
                setSource(content);
        }).catch((sourceError: unknown) => {
            if (!cancelled) {
                setError(sourceError instanceof Error ? sourceError.message : 'Unable to load the sanitized source API.');
            }
        });
        return () => { cancelled = true; };
    }, [candidate.candidate_id, candidate.source_path, importSessionId, loadSource, projectId]);
    return <DialogLayer><div className="modal-overlay bruno-native-review-overlay" {...dialogBackdropProps(onClose)}>
      <section ref={dialogRef} className="modal-content bruno-native-review-dialog bruno-native-source-dialog" role="dialog" aria-modal="true" aria-labelledby="bruno-native-source-dialog-title" aria-describedby="bruno-native-source-dialog-source">
        <h2 className="sr-only">Inspect source API</h2>
        <header className="bruno-native-review-dialog-header">
          <div>
            <h3 id="bruno-native-source-dialog-title">Inspect source API</h3>
            <p id="bruno-native-source-dialog-source">{candidate.source_path}</p>
          </div>
          <button ref={closeButtonRef} type="button" className="btn btn-ghost bruno-native-review-dialog-close" aria-label={'Close source inspection for ' + candidate.source_path} onClick={onClose}>×</button>
        </header>
        <div className="bruno-native-review-dialog-body bruno-native-source-dialog-body">
          <section className="bruno-native-review-section bruno-native-source-section">
            <h4>Source API</h4>
            {error
            ? <p role="alert">{error}</p>
            : source == null
                ? <p className="bruno-native-source-loading">Loading source…</p>
                : <SourceCodeViewer className="bruno-native-source-viewer" sourcePath={candidate.source_path} value={source}/>}
          </section>
        </div>
        <footer className="bruno-native-review-dialog-footer">
          <button type="button" className="btn btn-secondary" onClick={onClose}>Close</button>
        </footer>
      </section>
    </div></DialogLayer>;
}
function SkippedFilesList({ files, total }: {
    files: ReadonlyArray<{ path: string; reason: string }>;
    total: number;
}) {
    if (total === 0)
        return null;
    return (<details className="bruno-skipped-files">
      <summary>{countLabel(total, 'file')} skipped</summary>
      <p>Not collection content, so not imported or counted.</p>
      <ul>
        {files.map(file => <li key={file.path}><code>{file.path}</code> <span>{SKIPPED_FILE_REASONS[file.reason] || file.reason}</span></li>)}
        {total > files.length && <li>…and {total - files.length} more</li>}
      </ul>
    </details>);
}
// Runtime settings the review applied to one request: the endpoint's answer,
// shown in the evidence tabs, and the changes the commit replays.
type BrunoRuntimeEdit = {
    script?: ScriptDefinition;
    changes: Record<string, { path: string; value: unknown }>;
};
// The converted settings of one request, in the terms a load tester checks.
const AUTH_MODE_LABELS = new Map<string, string>([
    ['', 'None'], ['none', 'None'], ['noauth', 'None'], ['no_auth', 'None'],
    ['basic', 'Basic'], ['bearer', 'Bearer token'], ['digest', 'Digest'], ['inherit', 'Inherited'],
    ['unsupported', 'Not supported; needs translation before replay'],
]);
function BrunoRuntimeSettings({ candidate, scriptName, limits, onReview }: {
    candidate: BrunoNativeScriptCandidate;
    // The name the script is saved under, which names its transaction.
    scriptName: string;
    limits: readonly string[];
    onReview: () => void;
}) {
    const script = candidate.script;
    const action = script.actions[0];
    const http = script.config?.http;
    const preserved = script.metadata?.import?.preserved || {};
    const fields = (preserved.effective_fields && typeof preserved.effective_fields === 'object' ? preserved.effective_fields : {}) as Record<string, unknown>;
    const auth = typeof preserved.effective_auth === 'string' ? preserved.effective_auth : '';
    const timeoutDefaulted = (candidate.diagnostics || []).some(diagnostic => diagnostic.code === 'bruno_unbounded_timeout_defaulted');
    const rows: Array<[string, string]> = [
        ['Request timeout', action?.timeout_ms
                ? `${action.timeout_ms.toLocaleString()} ms${timeoutDefaulted ? ' (Bruno’s 0, no limit, became the APEX default)' : ''}`
                : 'APEX default'],
        ['Redirects', action?.max_redirects == null ? 'APEX default' : action.max_redirects === 0 ? 'Not followed' : `Up to ${action.max_redirects}`],
        ['URL encoding', fields.encode_url === true ? 'Encoded, as Bruno does' : fields.encode_url === false ? 'Sent as written' : 'APEX default'],
        ['Cookies', http?.cookies_enabled === false ? 'Not kept' : http?.clear_cookies_per_iteration ? 'Kept within an iteration, cleared between iterations' : 'Kept across iterations'],
        ['Authentication', AUTH_MODE_LABELS.get(auth) ?? auth],
        ['Trace context', http?.traceparent ? 'Adds a W3C traceparent header' : 'Not added'],
    ];
    if (script.config?.run_logic?.auto_transactions === 'none')
        rows.push(['Transactions', `One per iteration, named “${scriptName}”, excluding think time`]);
    return (<>
      <h3>Runtime settings</h3>
      <p>Converted from the Bruno request and the folders and collection it inherits from.</p>
      <dl className="bruno-details bruno-runtime-settings">
        {rows.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}
      </dl>
      {limits.length > 0
            ? <p>{limits.join(', ')} {limits.length === 1 ? 'needs' : 'need'} translation before replay. <button type="button" className="btn btn-secondary" onClick={onReview}>Review conversion findings</button></p>
            : <p>No source behavior in this collection needs translation.</p>}
    </>);
}
// The request comes first; import provenance and hashes stay one click away.
function BrunoDSLPreview({ script }: {
    script: ScriptDefinition;
}) {
    const { metadata, name, actions, ...rest } = script;
    return (<>
      <p>Inspection draft, starting at the request. Pending input and credential choices apply when saving.</p>
      <SourceCodeViewer ariaLabel="Bruno DSL preview" semanticMode="apex-dsl" sourcePath="draft.json" value={JSON.stringify({ name, actions, ...rest }, null, 2)}/>
      {metadata && (<details className="bruno-provenance">
          <summary>Import provenance and hashes</summary>
          <SourceCodeViewer ariaLabel="Bruno import provenance" sourcePath="import-metadata.json" value={JSON.stringify(metadata, null, 2)}/>
        </details>)}
    </>);
}
function BrunoSourceMappings({ candidate, onInspect }: {
    candidate: BrunoNativeScriptCandidate;
    onInspect: () => void;
}) {
    const mappings = candidate.source_mappings || [];
    return (<>
      <p>Source files behind {candidate.source_path}. This inventory is not a line-by-line parity guarantee.</p>
      <button type="button" className="btn btn-secondary" onClick={onInspect}>Inspect sanitized source</button>
      {mappings.length === 0
            ? <p>No source files are mapped to this API.</p>
            : (<table className="bruno-source-mapping-table">
              <thead><tr><th>Role</th><th>Source file</th></tr></thead>
              <tbody>{mappings.map(mapping => <tr key={`${mapping.role}:${mapping.path}`}><td>{mapping.role}</td><td><code>{mapping.path}</code></td></tr>)}</tbody>
            </table>)}
      {mappings.length > 0 && (<details className="bruno-provenance">
          <summary>SHA-256 hashes</summary>
          <SourceCodeViewer ariaLabel="Bruno source mappings" sourcePath="source-mappings.json" value={JSON.stringify(mappings, null, 2)}/>
        </details>)}
    </>);
}
function CollectionTreeItem({ item }: {
    item: BrunoCollectionItem;
}) {
    const [expanded, setExpanded] = useState(false);
    const hasChildren = Boolean(item.children?.length);
    return (<li>
      <div className="bruno-tree-row">
        {hasChildren && (<button type="button" className="btn btn-ghost bruno-tree-toggle" aria-expanded={expanded} aria-label={`${expanded ? 'Collapse' : 'Expand'} ${item.name}`} onClick={() => setExpanded(value => !value)}>
            {expanded ? 'Collapse' : 'Expand'}
          </button>)}
        <span className={`bruno-type bruno-type-${item.type}`}>{item.type}</span>
        <span>{item.name}</span>
        {!item.executable && <small>preserved only</small>}
        {item.has_scripts && <small>scripts</small>}
        {item.has_tests && <small>tests</small>}
      </div>
      {expanded && item.children && <CollectionTree items={item.children}/>}
    </li>);
}
function CollectionTree({ items }: {
    items: BrunoCollectionItem[];
}) {
    const [page, setPage] = useState(0);
    const pageCount = Math.max(1, Math.ceil(items.length / COLLECTION_TREE_PAGE_SIZE));
    const safePage = Math.min(page, pageCount - 1);
    const start = safePage * COLLECTION_TREE_PAGE_SIZE;
    const visibleItems = items.slice(start, start + COLLECTION_TREE_PAGE_SIZE);
    useEffect(() => setPage(0), [items]);
    if (items.length === 0)
        return <p className="bruno-empty">No collection items were detected.</p>;
    return (<>
      <ul className="bruno-tree">
        {visibleItems.map(item => <CollectionTreeItem key={`${item.uid}-${item.path}`} item={item}/>)}
      </ul>
      {pageCount > 1 && (<nav className="bruno-native-table-pagination" aria-label="Collection tree pages">
          <span>Items {start + 1}–{Math.min(start + COLLECTION_TREE_PAGE_SIZE, items.length)} of {items.length}</span>
          <button type="button" className="btn btn-ghost" disabled={safePage === 0} onClick={() => setPage(value => Math.max(0, value - 1))}>Previous {COLLECTION_TREE_PAGE_SIZE}</button>
          <button type="button" className="btn btn-ghost" disabled={safePage + 1 >= pageCount} onClick={() => setPage(value => Math.min(pageCount - 1, value + 1))}>Next {COLLECTION_TREE_PAGE_SIZE}</button>
        </nav>)}
    </>);
}
function sameInitialFileList(left: readonly File[], right: readonly File[]): boolean {
    return left.length === right.length && left.every((file, index) => file === right[index]);
}
export default function BrunoImport({ initialFiles, initialOutputMode, projectId, folderId, onFolderChange, destinationFolderManagedExternally = false, onImported, onEdit, onClose, onOperationBusyChange }: Props) {
    const api = useApi();
    const hasTopbar = useHasTopbarContributionProvider();
    // The surface's destination, shown here when the surface manages it.
    const externalDestination = useImportDestination();
    const externalDestinationLabel = useImportDestinationLabel();
    const externalDestinationRef = useRef<HTMLDivElement>(null);
    const fileInputRef = useRef<HTMLInputElement>(null);
    const directoryInputRef = useRef<HTMLInputElement>(null);
    const folderCreateRequestRef = useRef(0);
    const [files, setFiles] = useState<File[]>(initialFiles || []);
    const outputMode: OutputMode = 'native_requests';
    const [inspection, setInspection] = useState<BrunoInspectResponse | null>(null);
    const inspectionRef = useRef<BrunoInspectResponse | null>(inspection);
    inspectionRef.current = inspection;
    const [protectedSessionNow, setProtectedSessionNow] = useState(() => Date.now());
    const [support, setSupport] = useState<BrunoSupportMatrixResponse | null>(null);
    const [folders, setFolders] = useState<Folder[]>([]);
    const [folderLoadError, setFolderLoadError] = useState('');
    const [folderLoading, setFolderLoading] = useState(() => Boolean(projectId && !destinationFolderManagedExternally));
    const [folderSelectionWarning, setFolderSelectionWarning] = useState('');
    const [folderReloadToken, setFolderReloadToken] = useState(0);
    const [localDestinationFolderId, setLocalDestinationFolderId] = useState(folderId ?? '');
    const destinationFolderId = folderId === undefined ? localDestinationFolderId : folderId || '';
    const selectDestinationFolder = useCallback((nextFolderId: string) => {
        setFolderSelectionWarning('');
        setLocalDestinationFolderId(nextFolderId);
        onFolderChange?.(nextFolderId);
    }, [onFolderChange]);
    const destinationFolderIdRef = useRef(destinationFolderId);
    destinationFolderIdRef.current = destinationFolderId;
    const selectDestinationFolderRef = useRef(selectDestinationFolder);
    selectDestinationFolderRef.current = selectDestinationFolder;
    const [newFolderName, setNewFolderName] = useState(() => suggestedBrunoFolderName(initialFiles || []));
    // A name the operator typed is kept; otherwise inspection replaces the
    // upload-based suggestion with the collection's declared name.
    const folderNameEditedRef = useRef(false);
    const [folderCreateError, setFolderCreateError] = useState('');
    const [creatingFolder, setCreatingFolder] = useState(false);
    const [folderCreationAccess, setFolderCreationAccess] = useState<FolderCreationAccess>(projectId ? 'checking' : 'denied');
    const [selectedCandidateIds, setSelectedCandidateIds] = useState<string[]>([]);
    const [nativeCandidateLimit, setNativeCandidateLimit] = useState(NATIVE_CANDIDATE_PAGE_SIZE);
    const [nativeCandidateSort, setNativeCandidateSort] = useState<{
        key: NativeCandidateSortKey;
        direction: 'asc' | 'desc';
    }>({ key: 'sequence', direction: 'asc' });
    const [nativeFindingPage, setNativeFindingPage] = useState(0);
    const [selectedNativeFindingId, setSelectedNativeFindingId] = useState('');
    const [nativeNameOverrides, setNativeNameOverrides] = useState<Record<string, string>>({});
    const [acknowledgedFindingIds, setAcknowledgedFindingIds] = useState<string[]>([]);
    const [nativeSaveModes, setNativeSaveModes] = useState<Record<string, NativeSaveMode>>({});
    const [headerRepairs, setHeaderRepairs] = useState<Record<string, HeaderRepairChoice>>({});
    const [nativeReviewCandidateId, setNativeReviewCandidateId] = useState<string | null>(null);
    const [nativeSourceCandidateId, setNativeSourceCandidateId] = useState<string | null>(null);
    const [activeInspectionTab, setActiveInspectionTab] = useState<ImportReviewTab>('review');
    const [migrateSecrets, setMigrateSecrets] = useState(false);
    const [preparedSecrets, setPreparedSecrets] = useState<PreparedSecretBindings | null>(null);
    const [credentialDestinationState, setCredentialDestinationState] = useState<Record<string, RequirementDestinationState>>({});
    const [configuredCredentialReviewIdentity, setConfiguredCredentialReviewIdentity] = useState('');
    const secretBindingsRef = useRef<Record<string, string>>({});
    const credentialReviewRef = useRef<SecretBindingReviewHandle | null>(null);
    // Shared assets › Secrets open over the review, which keeps its place.
    const [secretsOpen, setSecretsOpen] = useState(false);
  const [sharedAssetsSection, setSharedAssetsSection] = useState<'secrets' | 'test-data'>('secrets');
    const [committed, setCommitted] = useState<CommitBrunoImportResponse | null>(null);
    // Project secrets the saved scripts still need a value for: as the server
    // reported at save, or as re-checked for that save when Secrets closed.
    // Null when unknown.
    const [rechecked, setRechecked] = useState<{ receipt: CommitBrunoImportResponse; names: string[] } | null>(null);
    const scenario = useImportScenario(projectId);
    const secretsStillUnset = !committed
        ? null
        : rechecked?.receipt === committed ? rechecked.names : committed.unconfigured_secret_names ?? null;
    // An inspected collection and its review choices live only here until committed.
    useUnsavedWorkGuard('bruno-import', 'Bruno import review', Boolean(inspection) && !committed, () => undefined);
    // Bruno artifacts never leave the server, so collection values are collected
    // here and applied server-side by the native commit rather than through the
    // generic shared-values apply endpoint.
    const [setupOpen, setSetupOpen] = useState(false);
    const [apiSearch, setApiSearch] = useState('');
    const [apiFilter, setApiFilter] = useState('all');
    const [apiSelectionOpen, setAPISelectionOpen] = useState(false);
    const [evidenceCandidateId, setEvidenceCandidateId] = useState('');
    const goToReviewTab = (requested: BrunoInspectionTab) => {
        if (requested === 'source_apis') {
            setAPISelectionOpen(true);
            requestAnimationFrame(() => document.getElementById('bruno-api-selection')?.focus());
            return;
        }
        const tab: ImportReviewTab = requested === 'import' ? 'review' : requested;
        setActiveInspectionTab(tab);
        requestAnimationFrame(() => document.getElementById(`bruno-inspection-tab-${tab}`)?.focus());
    };
    const [sharedValueSelections, setSharedValueSelections] = useState<Record<string, string>>({});
    // Generated-value rows the operator changed from their suggested state.
    const [generatedValueChoices, setGeneratedValueChoices] = useState<Record<string, boolean>>({});
    // Inputs read from a data pool or generated, by shared-value candidate ID.
    const [inputBindings, setInputBindings] = useState<Record<string, BrunoInputBinding>>({});
    // Runtime settings applied in review, per native candidate, for the
    // inspection that holds them. The settings endpoint validates each edit
    // against a display copy; the commit replays the changes on the server's
    // own candidate.
    const [runtimeEdits, setRuntimeEdits] = useState<{ sessionId: string; candidates: Record<string, BrunoRuntimeEdit> }>({ sessionId: '', candidates: {} });
    const [runtimeSettingsEditing, setRuntimeSettingsEditing] = useState(false);
    const [loading, setLoading] = useState(false);
    // Set only while the source is inspected; loading also covers saving.
    const [inspecting, setInspecting] = useState(false);
    const [error, setError] = useState('');
    const [notice, setNotice] = useState('');
    // A drop's own problem, shown on the source card it was dropped on.
    const [sourceDropError, setSourceDropError] = useState('');
    const operationBusy = loading || folderLoading || creatingFolder;
    useEffect(() => {
        onOperationBusyChange?.(operationBusy);
        return () => onOperationBusyChange?.(false);
    }, [onOperationBusyChange, operationBusy]);
    const sourceGenerationRef = useRef(0);
    // Counts inspections and saves started, so a native drop read meanwhile
    // yields to them (see handleNativeSourceDrop).
    const sourceOperationRef = useRef(0);
    const mountedRef = useRef(true);
    const [sourceGeneration, setSourceGeneration] = useState(0);
    const credentialReviewIdentity = `${sourceGeneration}:${projectId || ''}`;
    const projectSecretsConfiguredForReview = configuredCredentialReviewIdentity === credentialReviewIdentity;
    const advanceSourceGeneration = useCallback(() => {
        const next = sourceGenerationRef.current + 1;
        sourceGenerationRef.current = next;
        setSourceGeneration(next);
        setSourceDropError('');
        setNativeReviewCandidateId(null);
        setCredentialDestinationState({});
        setNativeCandidateLimit(NATIVE_CANDIDATE_PAGE_SIZE);
        setNativeFindingPage(0);
        return next;
    }, []);
    const sourceProjectIdRef = useRef(projectId);
    sourceProjectIdRef.current = projectId;
    const resetProjectIdRef = useRef(projectId);
    useEffect(() => {
        mountedRef.current = true;
        return () => {
            mountedRef.current = false;
            // Invalidate inspection and commit continuations before they can invoke
            // callbacks or update state after this import view has been left.
            sourceGenerationRef.current += 1;
        };
    }, []);
    useEffect(() => {
        directoryInputRef.current?.setAttribute('webkitdirectory', '');
        directoryInputRef.current?.setAttribute('directory', '');
    }, []);
    useEffect(() => {
        if (!inspection?.import_session_id)
            return;
        setActiveInspectionTab('review');
    }, [inspection?.import_session_id, outputMode]);
    const appliedInitialSourceRef = useRef<{ files: File[]; outputMode: OutputMode | null | undefined } | null>(null);
    useEffect(() => {
        if (!initialFiles || initialFiles.length === 0) {
            return;
        }
        const previous = appliedInitialSourceRef.current;
        if (
            previous
            && previous.outputMode === initialOutputMode
            && sameInitialFileList(previous.files, initialFiles)
        ) {
            return;
        }
        appliedInitialSourceRef.current = { files: initialFiles, outputMode: initialOutputMode };
        const nextFiles = filterUsableBrunoFiles(initialFiles);
        const sizeCheck = nextFiles.length > 0
            ? validateImportFilesTotalSize('bruno', nextFiles, 'Bruno source bundle')
            : ({ ok: true } as const);
        advanceSourceGeneration();
        setFiles(sizeCheck.ok ? nextFiles : []);
        folderNameEditedRef.current = false;
        setNewFolderName(suggestedBrunoFolderName(sizeCheck.ok ? nextFiles : []));
        setFolderCreateError('');
        setCreatingFolder(false);
        setInspection(null);
        setCommitted(null);
        setPreparedSecrets(null);
        setMigrateSecrets(false);
        secretBindingsRef.current = {};
        setLoading(false);
        setError('');
        if (!sizeCheck.ok) {
            setSourceDropError(sizeCheck.message);
        }
        else if (nextFiles.length === 0) {
            setSourceDropError('Nothing to import was found there. Drop a collection folder with its files, an archive or a request file.');
        }
        setNotice('');
        setSelectedCandidateIds([]);
        setNativeNameOverrides({});
        setAcknowledgedFindingIds([]);
        setNativeSaveModes({});
        setHeaderRepairs({});
    }, [advanceSourceGeneration, initialFiles, initialOutputMode]);
    useEffect(() => {
        if (resetProjectIdRef.current === projectId)
            return;
        folderCreateRequestRef.current += 1;
        resetProjectIdRef.current = projectId;
        advanceSourceGeneration();
        setInspection(null);
        setCommitted(null);
        setPreparedSecrets(null);
        setMigrateSecrets(false);
        secretBindingsRef.current = {};
        setLoading(false);
        setError('');
        setNotice('');
        setSelectedCandidateIds([]);
        setNativeNameOverrides({});
        setAcknowledgedFindingIds([]);
        setNativeSaveModes({});
        setHeaderRepairs({});
        selectDestinationFolder('');
        setFolderCreateError('');
        setCreatingFolder(false);
    }, [advanceSourceGeneration, projectId, selectDestinationFolder]);
    useEffect(() => {
        let cancelled = false;
        const shouldLoadFolders = Boolean(projectId && !destinationFolderManagedExternally);
        setFolderLoading(shouldLoadFolders);
        setFolderLoadError('');
        if (shouldLoadFolders)
            setFolders([]);
        void Promise.all([
            api.getBrunoSupportMatrix().catch(() => null),
            projectId && !destinationFolderManagedExternally
                ? api.listFolders(projectId, 'scripts')
                    .then(response => ({ ...response, loadError: '' }))
                    .catch(cause => ({
                    folders: [] as Folder[],
                    count: 0,
                    loadError: getErrorMessage(cause, 'Unable to load destination folders.'),
                }))
                : Promise.resolve({ folders: [] as Folder[], count: 0, loadError: '' }),
        ]).then(([matrix, folderResponse]) => {
            if (cancelled)
                return;
            setSupport(matrix);
            const loadedFolders = folderResponse.folders || [];
            setFolders(loadedFolders);
            setFolderLoadError(folderResponse.loadError);
            setFolderLoading(false);
            const selectedFolderID = destinationFolderIdRef.current;
            if (shouldLoadFolders && selectedFolderID && (folderResponse.loadError || !loadedFolders.some(folder => folder.id === selectedFolderID))) {
                selectDestinationFolderRef.current('');
                setFolderSelectionWarning(folderResponse.loadError
                    ? 'The selected destination was cleared because its folder could not be revalidated. Retry loading folders before saving.'
                    : 'The previously selected destination folder no longer exists in this project. Select another script folder before saving.');
            }
        });
        return () => { cancelled = true; };
    }, [api, destinationFolderManagedExternally, folderReloadToken, projectId]);
    useEffect(() => {
        if (!projectId || destinationFolderManagedExternally) {
            setFolderCreationAccess('denied');
            return;
        }
        let cancelled = false;
        setFolderCreationAccess('checking');
        void api.getAuthEffectiveAccess(projectId)
            .then(response => {
            if (cancelled)
                return;
            setFolderCreationAccess(canCreateScriptFolders(response.resources || [])
                ? 'allowed'
                : 'denied');
        })
            .catch(() => {
            if (!cancelled)
                setFolderCreationAccess('unavailable');
        });
        return () => { cancelled = true; };
    }, [api, destinationFolderManagedExternally, projectId]);
    const nativeCandidates = useMemo(() => inspection?.result.output_mode === 'native_requests' ? inspection.result.scripts : [], [inspection]);
    const skippedFiles = inspection?.result.skipped_files || [];
    const skippedFileTotal = Math.max(inspection?.result.skipped_file_count ?? 0, skippedFiles.length);
    const keptHeaders = inspection?.result.kept_headers || [];
    const capabilities = inspection?.result.capabilities;
    const convertedHooks = capabilities?.converted_hooks ?? 0;
    const unconvertedHooks = capabilities?.unconverted_hooks ?? 0;
    const hookTotal = convertedHooks + unconvertedHooks;
    // Only source behavior the conversion could not carry over is a limit.
    const conversionLimits = capabilities ? [
        capabilities.has_javascript ? (unconvertedHooks > 0 ? countLabel(unconvertedHooks, 'JavaScript hook') : 'JavaScript') : '',
        capabilities.has_npm_dependencies ? 'npm dependencies' : '',
        capabilities.has_local_modules ? 'local modules' : '',
        capabilities.has_file_bodies ? 'file bodies' : '',
        capabilities.has_certificates ? 'certificates' : '',
        capabilities.has_bruno_apps ? 'Bruno Apps' : '',
    ].filter(Boolean) : [];
    const evidenceCandidate = nativeCandidates.find(candidate => candidate.candidate_id === evidenceCandidateId) || nativeCandidates[0];
    const reviewedRuntime = runtimeEdits.sessionId && runtimeEdits.sessionId === inspection?.import_session_id ? runtimeEdits.candidates : {};
    // The evidence tabs show the request as its applied runtime edits leave it.
    const evidenceScript = evidenceCandidate ? reviewedRuntime[evidenceCandidate.candidate_id]?.script ?? evidenceCandidate.script : null;
    const railHost = useImportReviewRailHost();
    const offloadToRail = railHost.hosted;
    const brunoCoverageData = useMemo<ImportCoverageData | null>(() => {
        if (!support) return null;
        return {
            subtitle: 'Native HTTP API batch conversion from Bruno & OpenCollection bundles',
            supportedProtocols: support.request_types?.length ? support.request_types : ['HTTP / REST'],
            sections: [
                {
                    key: 'formats',
                    tone: 'success',
                    title: 'Supported source formats',
                    unitSingular: 'format',
                    unitPlural: 'formats',
                    preview: (support.source_formats || ['OpenCollection YAML', '.bru requests']).join(', '),
                    items: (support.source_formats || []).map((format, index) => ({
                        id: `fmt-${index}`,
                        label: format,
                        detail: 'Converted into deterministic native HTTP script candidates',
                    })),
                },
                ...(support.intentional_extensions?.length ? [{
                    key: 'extensions',
                    tone: 'info' as const,
                    title: 'Translated extensions & hooks',
                    unitSingular: 'extension',
                    unitPlural: 'extensions',
                    preview: support.intentional_extensions.slice(0, 3).join(', '),
                    items: support.intentional_extensions.map((ext, index) => ({
                        id: `ext-${index}`,
                        label: ext,
                    })),
                }] : []),
            ],
            notes: typeof support.retention?.advisory === 'string' && support.retention.advisory
                ? [support.retention.advisory]
                : undefined,
        };
    }, [support]);
    usePublishImportCoverage(brunoCoverageData);

    usePublishReviewedImportScript(
        evidenceScript ?? evidenceCandidate?.script ?? nativeCandidates[0]?.script ?? null,
        activeInspectionTab === 'data' ? 'parameter-data' : 'imported-metadata',
    );
    const recordRuntimeEdit = (sessionId: string, candidateId: string, changes: SettingChange[], script?: ScriptDefinition) => setRuntimeEdits(previous => {
        const candidates = previous.sessionId === sessionId ? previous.candidates : {};
        const current = candidates[candidateId];
        const merged = { ...current?.changes };
        for (const change of changes)
            if (!change.parameter)
                merged[change.path] = { path: change.path, value: change.value ?? null };
        return { sessionId, candidates: { ...candidates, [candidateId]: { script: script ?? current?.script, changes: merged } } };
    });
    const errorIntent = useMemo(() => {
        const statuses = new Set<number>();
        let requests = 0;
        for (const candidate of nativeCandidates) {
            const expected = expectedErrorStatuses(candidate);
            if (expected.length === 0)
                continue;
            requests += 1;
            expected.forEach(status => statuses.add(status));
        }
        return { requests, statuses: [...statuses].sort((left, right) => left - right) };
    }, [nativeCandidates]);
    const sortedNativeCandidates = useMemo(() => {
        const selectedIDs = new Set(selectedCandidateIds);
        const direction = nativeCandidateSort.direction === 'asc' ? 1 : -1;
        return nativeCandidates.filter(candidate => {
            const text = `${candidate.source_path} ${candidate.script.name} ${nativeCandidateMethod(candidate)} ${nativeCandidateTarget(candidate)}`.toLowerCase();
            const review = nativeCandidateReviewFindings(candidate).length > 0;
            const blocked = review || brunoMissingVariables([candidate], inspection?.shared_values, sharedValueSelections, inputBindings).length > 0 || brunoCandidateNeedsSecrets(candidate, selectedIDs.has(candidate.candidate_id) ? credentialDestinationState : {});
            return text.includes(apiSearch.toLowerCase()) && (apiFilter === 'all' || (apiFilter === 'review' ? review : apiFilter === 'blocked' ? blocked : !blocked));
        }).sort((left, right) => {
            const comparison = nativeCandidateSortValue(left, nativeCandidateSort.key)
                .localeCompare(nativeCandidateSortValue(right, nativeCandidateSort.key), undefined, { numeric: true, sensitivity: 'base' });
            return comparison === 0 ? left.candidate_id.localeCompare(right.candidate_id) : comparison * direction;
        });
    }, [nativeCandidateSort, nativeCandidates, apiSearch, apiFilter, inspection?.shared_values, sharedValueSelections, inputBindings, selectedCandidateIds, credentialDestinationState]);
    const selectedCandidateIdSet = useMemo(() => new Set(selectedCandidateIds), [selectedCandidateIds]);
    const visibleNativeCandidates = useMemo(() => sortedNativeCandidates.slice(0, nativeCandidateLimit), [nativeCandidateLimit, sortedNativeCandidates]);
    const hasMoreNativeCandidates = visibleNativeCandidates.length < sortedNativeCandidates.length;
    const loadMoreNativeCandidates = useCallback(() => {
        setNativeCandidateLimit(current => Math.min(sortedNativeCandidates.length, current + NATIVE_CANDIDATE_PAGE_SIZE));
    }, [sortedNativeCandidates.length]);
    const { scrollRef: nativeTableWrapRef, handleScroll: handleNativeTableScroll } = useInfiniteScrollTrigger<HTMLDivElement>({
        hasMore: hasMoreNativeCandidates,
        loading: false,
        onLoadMore: loadMoreNativeCandidates,
        contentCount: visibleNativeCandidates.length,
    });
    const nativeReviewCandidate = useMemo(() => nativeCandidates.find(candidate => candidate.candidate_id === nativeReviewCandidateId) || null, [nativeCandidates, nativeReviewCandidateId]);
    const nativeSourceCandidate = useMemo(() => nativeCandidates.find(candidate => candidate.candidate_id === nativeSourceCandidateId) || null, [nativeCandidates, nativeSourceCandidateId]);
    const destinationFolderOptions = useMemo(() => brunoDestinationFolderOptions(folders), [folders]);
    const selectedDestinationFolderLabel = destinationFolderManagedExternally
        ? externalDestinationLabel
        : (destinationFolderOptions.find(option => option.folder.id === destinationFolderId)?.label || '');
    const selectedNativeCandidates = useMemo(() => nativeCandidates.filter(candidate => selectedCandidateIdSet.has(candidate.candidate_id)), [nativeCandidates, selectedCandidateIdSet]);
    const requirements = useMemo(() => {
        const selectedRequirements = selectedNativeCandidates
            .flatMap(candidate => candidate.secret_requirements || []);
        const all = nativeCandidates.length > 0
            ? selectedRequirements
            : inspection?.result.secret_requirements || [];
        return aggregateBrunoSecretRequirements(all);
    }, [inspection, nativeCandidates.length, selectedNativeCandidates]);
    const credentialRequirements = useMemo<SecretBindingRequirement[]>(() => requirements.map(requirement => {
        const presentation = brunoSecretPresentation(requirement);
        return {
            id: requirement.id,
            path: requirement.path,
            label: presentation.label,
            context: presentation.cardContext,
            suggested_name: requirement.suggested_name,
            replacement: requirement.replacement,
            source_variable: requirement.source_variable,
            unresolved_source_variable: requirement.unresolved_source_variable,
            affected_paths: requirement.affected_paths,
            source_value_available: requirement.source_value_available,
            destination_value_preserved: requirement.destination_value_preserved,
            preservation_unavailable_reason: requirement.preservation_unavailable_reason,
            preservation_unavailable_description: presentation.preservationUnavailableDescription,
        };
    }), [requirements]);
    const sourceMigrationAvailable = Boolean(support?.secret_store?.source_secret_migration_policy_enabled
        && support.secret_store.writable
        && requirements.some(requirement => requirement.source_value_available));
    const selectedBytes = useMemo(() => files.reduce((total, file) => total + file.size, 0), [files]);
    const importDisabled = support?.import_enabled === false;
    // Bruno import publishes encrypted source artifacts during inspection, so it
    // cannot run without an envelope key — and the server masks that failure as a
    // generic error. An unconfigured controller now provisions a local key for
    // itself, leaving only a production posture unable to retain source. Report
    // that before the source bundle, destination folder, and profile have all
    // been filled in for nothing.
    const sourceRetentionUnavailable = support?.retention?.available === false;
    const sourceRetentionMessage = typeof support?.retention?.unavailable_reason === 'string'
        ? support.retention.unavailable_reason
        : 'Bruno import requires protected source retention, which needs an envelope key. Ask an operator to configure the wrapping master key and restart the controller.';
    // Key custody is an operator advisory, not a blocker: import works, and the
    // note says who holds the key rather than letting the UI imply managed custody.
    const sourceRetentionAdvisory = !sourceRetentionUnavailable && typeof support?.retention?.advisory === 'string'
        ? support.retention.advisory
        : '';
    const canInspect = Boolean(projectId && files.length > 0 && !loading && !creatingFolder && !importDisabled && !sourceRetentionUnavailable);
    const allNativeCandidatesSelected = nativeCandidates.length > 0
        && selectedNativeCandidates.length === nativeCandidates.length;
    const someNativeCandidatesSelected = selectedNativeCandidates.length > 0 && !allNativeCandidatesSelected;
    const nativeIdentityError = useMemo(() => nativeCandidateIdentityError(nativeCandidates), [nativeCandidates]);
    const nativeReviewFindings = useMemo(() => Array.from(new Map(selectedNativeCandidates.flatMap(candidate => (candidate.diagnostics || []).flatMap(diagnostic => {
        const id = nativeFindingID(diagnostic);
        if (!diagnostic.acknowledgement_required || !id)
            return [];
        // Left-out headers read differently from headers fixed in place, so
        // they form their own group in the finding queue.
        const leftOut = diagnostic.header_repair?.omitted === true;
        return [[id, {
                    id,
                    code: diagnostic.code || '',
                    group: `${diagnostic.code || ''}${leftOut ? ':left-out' : ''}`,
                    leftOut,
                    sourcePath: candidate.source_path || candidate.script.name,
                    message: diagnostic.message || diagnostic.code || 'Imported behavior requires review.',
                    headerRepair: diagnostic.header_repair,
                }] as const];
    }))).values()).sort((left, right) => left.group.localeCompare(right.group) || left.id.localeCompare(right.id)), [selectedNativeCandidates]);
    const nativeReviewFindingIds = useMemo(() => nativeReviewFindings.map(finding => finding.id), [nativeReviewFindings]);
    const nativeFindingCounts = useMemo(() => {
        const counts = new Map<string, number>();
        nativeReviewFindings.forEach(finding => counts.set(finding.group, (counts.get(finding.group) || 0) + 1));
        return counts;
    }, [nativeReviewFindings]);
    const acknowledgedFindingIdSet = useMemo(() => new Set(acknowledgedFindingIds), [acknowledgedFindingIds]);
    // A header fix chosen for a finding resolves it, so it needs no acknowledgement
    // and no longer blocks replay.
    const selectedHeaderRepairs = useMemo(() => Object.fromEntries(nativeReviewFindings
        .filter(finding => finding.headerRepair && headerRepairs[finding.id])
        .map(finding => [finding.id, headerRepairs[finding.id]])), [headerRepairs, nativeReviewFindings]);
    const replayBlockingFindingCount = nativeReviewFindings.filter(finding => !selectedHeaderRepairs[finding.id]).length;
    const unacknowledgedReviewFindings = useMemo(() => nativeReviewFindings.filter(finding => !acknowledgedFindingIdSet.has(finding.id) && !selectedHeaderRepairs[finding.id]), [acknowledgedFindingIdSet, nativeReviewFindings, selectedHeaderRepairs]);
    const unacknowledgedFindingIds = useMemo(() => unacknowledgedReviewFindings.map(finding => finding.id), [unacknowledgedReviewFindings]);
    const nativeFindingPageCount = Math.max(1, Math.ceil(nativeReviewFindings.length / NATIVE_FINDING_PAGE_SIZE));
    const safeNativeFindingPage = Math.min(nativeFindingPage, nativeFindingPageCount - 1);
    const nativeFindingPageStart = safeNativeFindingPage * NATIVE_FINDING_PAGE_SIZE;
    const visibleNativeReviewFindings = useMemo(() => nativeReviewFindings.slice(nativeFindingPageStart, nativeFindingPageStart + NATIVE_FINDING_PAGE_SIZE), [nativeFindingPageStart, nativeReviewFindings]);
    const selectedNativeFinding = visibleNativeReviewFindings.find(finding => finding.id === selectedNativeFindingId) || visibleNativeReviewFindings[0];
    const nextNativeFinding = visibleNativeReviewFindings.find(finding => !acknowledgedFindingIdSet.has(finding.id) && !selectedHeaderRepairs[finding.id] && finding.id !== selectedNativeFinding?.id);
    const selectedNativeMissingVariables = brunoMissingVariables(selectedNativeCandidates, inspection?.shared_values, sharedValueSelections, inputBindings);
    const generatedValueGroups = useMemo(() => brunoGeneratedValueGroups(selectedNativeCandidates), [selectedNativeCandidates]);
    const loadDataPools = useCallback(async () => projectId ? (await api.listDataPools(projectId)).data_pools || [] : [], [api, projectId]);
    const [projectSecrets, setProjectSecrets] = useState<string[]>([]);
    const projectSecretsRef = useRef(projectSecrets);
    projectSecretsRef.current = projectSecrets;
    const [projectSecretsReloadSeq, setProjectSecretsReloadSeq] = useState(0);
    const needsSecretNames = Boolean(
        inspection?.shared_values?.candidates?.some(candidate => candidate.kind === 'source_variable' && candidate.credential_shaped)
        || Object.values(inspection?.previous_inputs || {}).some(input => input?.mode === 'secret'),
    );
    const listProjectSecrets = typeof api.listProjectSecrets === 'function' ? api.listProjectSecrets : undefined;
    const loadedSecretsProjectIdRef = useRef<string | undefined>(undefined);
    useEffect(() => {
        if (!needsSecretNames || !projectId || !listProjectSecrets) {
            loadedSecretsProjectIdRef.current = undefined;
            setProjectSecrets(previous => previous.length === 0 ? previous : []);
            return;
        }
        if (loadedSecretsProjectIdRef.current !== projectId) {
            loadedSecretsProjectIdRef.current = undefined;
            setProjectSecrets(previous => previous.length === 0 ? previous : []);
        }
        let current = true;
        Promise.resolve(listProjectSecrets(projectId)).then(response => {
            if (!current)
                return;
            loadedSecretsProjectIdRef.current = projectId;
            setProjectSecrets((response?.secrets || []).map(secret => secret.name));
        }).catch(() => {
            if (!current)
                return;
            loadedSecretsProjectIdRef.current = undefined;
            setProjectSecrets(previous => previous.length === 0 ? previous : []);
        });
        return () => { current = false; };
    }, [listProjectSecrets, needsSecretNames, projectId, projectSecretsReloadSeq]);
    // A match from the same collection updates by default. A match on the
    // request path alone may belong to another collection, so it defaults to a copy.
    const nativeSaveMode = (candidate: BrunoNativeScriptCandidate): NativeSaveMode => nativeSaveModes[candidate.candidate_id]
        ?? (candidate.existing_script?.same_collection ? 'update' : 'copy');
    const nativeUpdatesExisting = (candidate: BrunoNativeScriptCandidate) => Boolean(candidate.existing_script) && nativeSaveMode(candidate) === 'update';
    // An updated script keeps its current name unless the operator renames it.
    const nativeDefaultName = (candidate: BrunoNativeScriptCandidate) => nativeUpdatesExisting(candidate) && candidate.existing_script
        ? candidate.existing_script.name
        : candidate.script.name;
    const nativeScriptName = (candidate: BrunoNativeScriptCandidate) => (nativeNameOverrides[candidate.candidate_id] ?? nativeDefaultName(candidate)).trim();
    const previouslyImportedCount = nativeCandidates.filter(candidate => candidate.existing_script?.same_collection).length;
    // A request-path match with no collection identity may belong to another collection.
    const pathOnlyMatchCount = nativeCandidates.filter(candidate => candidate.existing_script && !candidate.existing_script.same_collection).length;
    const existingMatchSummary = [
        previouslyImportedCount > 0 ? `${previouslyImportedCount} of ${nativeCandidates.length} already imported.` : '',
        pathOnlyMatchCount > 0 ? `${pathOnlyMatchCount} ${pathOnlyMatchCount === 1 ? 'matches a script' : 'match scripts'} only by request path and ${pathOnlyMatchCount === 1 ? 'defaults' : 'default'} to Create a copy.` : '',
    ].filter(Boolean).join(' ');
    const selectedNativeUpdates = selectedNativeCandidates.filter(nativeUpdatesExisting);
    const nativeCreatesScripts = selectedNativeUpdates.length < selectedNativeCandidates.length;
    const editedNativeUpdateCount = selectedNativeUpdates.filter(candidate => candidate.existing_script?.edited_since_import).length;
    const updatePlacementNote = selectedNativeUpdates.length > 0 ? '; updated scripts stay in their current folders' : '';
    const setNativeCandidateSelected = (candidateId: string, selected: boolean) => {
        setCredentialDestinationState({});
        setNativeFindingPage(0);
        setSelectedCandidateIds(previous => selected
            ? (previous.includes(candidateId) ? previous : [...previous, candidateId])
            : previous.filter(id => id !== candidateId));
    };
    const selectedNativeNames = selectedNativeCandidates.map(nativeScriptName);
    const duplicateNativeNames = new Set(selectedNativeNames.map(value => value.toLowerCase())).size !== selectedNativeNames.length;
    const credentialsValid = requirements.length === 0 || preparedSecrets?.valid === true;
    const deferredSecretCount = preparedSecrets?.configureLaterCount ?? 0;
    const protectedSessionExpiry = inspection?.expires_at
        ? Date.parse(inspection.expires_at)
        : Number.NaN;
    const protectedSessionExpired = Number.isFinite(protectedSessionExpiry)
        && protectedSessionExpiry <= protectedSessionNow;
    const protectedSessionLabel = Number.isFinite(protectedSessionExpiry)
        ? protectedSessionExpired
            ? 'This Bruno import session has expired. Re-inspect the source before saving.'
            : importReviewExpiresText(protectedSessionExpiry, protectedSessionNow)
        : '';
    // Native batches need a script folder. When none is chosen and this session
    // may create one, save creates the suggested folder instead of blocking.
    // A stale restored folder still asks for an explicit choice.
    // A folder that already carries the suggested name is reused, never duplicated.
    const suggestedFolderMatch = newFolderName.trim()
        ? destinationFolderOptions.find(({ folder }) => folder.name.trim().toLowerCase() === newFolderName.trim().toLowerCase())?.folder
        : undefined;
    const autoCreateFolderName = !destinationFolderManagedExternally && !destinationFolderId && !folderLoading && !folderLoadError && !folderSelectionWarning && folderCreationAccess === 'allowed' && !suggestedFolderMatch
        ? newFolderName.trim()
        : '';
    const suggestedFolderMatchId = suggestedFolderMatch?.id || '';
    useEffect(() => {
        // Preselect the folder named after this collection instead of leaving the choice blank.
        if (!destinationFolderManagedExternally && !destinationFolderIdRef.current && suggestedFolderMatchId && !folderSelectionWarning) {
            selectDestinationFolderRef.current(suggestedFolderMatchId);
        }
    }, [destinationFolderManagedExternally, folderSelectionWarning, suggestedFolderMatchId]);
    // One readiness model feeds every status line, count and tab badge, so
    // none of them can disagree.
    const sourceMissingInputCount = useMemo(() => brunoMissingVariables(selectedNativeCandidates, inspection?.shared_values, {}).length, [inspection?.shared_values, selectedNativeCandidates]);
    const readiness = {
        findingsToResolve: unacknowledgedFindingIds.length,
        credentialsPending: !committed && requirements.length > 0 && !credentialsValid,
        // After a save the server lists the project secrets still without a value.
        secretsNotConfigured: committed ? secretsStillUnset?.length ?? 0 : deferredSecretCount,
        secretsUnknown: Boolean(committed) && secretsStillUnset === null,
        inputsUnresolved: selectedNativeMissingVariables.length,
        inputsEntered: Math.max(0, sourceMissingInputCount - selectedNativeMissingVariables.length),
        destination: !nativeCreatesScripts && selectedNativeUpdates.length > 0
            ? 'Not needed: updated scripts stay in their folders'
            : destinationFolderId
                ? selectedDestinationFolderLabel || 'Selected script folder'
                : autoCreateFolderName
                    ? `New folder “${autoCreateFolderName}”, created on save`
                    : 'Choose a script folder',
    };
    const replayBlocked = replayBlockingFindingCount > 0 || readiness.inputsUnresolved > 0
        || readiness.secretsNotConfigured > 0 || readiness.credentialsPending;
    const saveBlockers: string[] = [];
    if (runtimeSettingsEditing)
        saveBlockers.push('Apply or cancel the runtime setting edits in Runtime settings.');
    if (protectedSessionExpired) {
        saveBlockers.push('This import session expired. Re-inspect the source to create a fresh review session.');
    }
    if (loading)
        saveBlockers.push('Wait for the current import operation to finish.');
    // Updated scripts keep their folders, so folder state matters only when the
    // batch creates scripts.
    if (nativeCreatesScripts && !destinationFolderManagedExternally && folderLoading)
        saveBlockers.push('Wait for destination folders to finish loading before saving.');
    if (nativeCreatesScripts && !destinationFolderManagedExternally && folderLoadError)
        saveBlockers.push(`Destination folders could not be loaded: ${folderLoadError} Retry loading folders before saving.`);
    if (creatingFolder)
        saveBlockers.push('Wait for destination folder creation to finish. The current destination cannot be used while its replacement is pending.');

    if (requirements.length > 0 && preparedSecrets === null) {
        saveBlockers.push('Wait for the credential review to finish preparing the selected credential choices.');
    }
    else if (!credentialsValid) {
        saveBlockers.push('Correct the invalid credential destination choices or secret reference names in Credentials.');
    }

    {
        // Updated scripts stay where they are, so only created scripts need a destination.
        if (nativeCreatesScripts && !destinationFolderId && !autoCreateFolderName) {
            if (destinationFolderManagedExternally) {
                saveBlockers.push('Select an existing script folder in Save destination; native batches cannot be saved to Project root.');
            }
            else if (!folderLoading && !folderLoadError && destinationFolderOptions.length > 0) {
                saveBlockers.push('Select an existing destination folder in Native HTTP conversion.');
            }
            else if (!folderLoading && !folderLoadError && folderCreationAccess === 'allowed') {
                saveBlockers.push(newFolderName.trim()
                    ? 'Create and select a destination folder in Native HTTP conversion.'
                    : 'Enter a name for the new script folder in Native HTTP conversion.');
            }
            else if (!folderLoading && !folderLoadError && folderCreationAccess === 'denied') {
                saveBlockers.push('No destination folder is available, and your current role cannot create project folders. Ask a Project Administrator to create a script folder, then reload this page and select it.');
            }
            else if (!folderLoading && !folderLoadError && folderCreationAccess === 'checking') {
                saveBlockers.push('No destination folder is available. Waiting for the folder-creation permission check to finish.');
            }
            else if (!folderLoading && !folderLoadError) {
                saveBlockers.push('No destination folder is available, and folder-creation permission could not be verified. Refresh the page or ask a Project Administrator to create a script folder.');
            }
        }
        if (selectedNativeCandidates.length === 0)
            saveBlockers.push('Select at least one API request to import.');
        if (selectedNativeNames.some(name => name === ''))
            saveBlockers.push('Enter a non-empty script name for every selected API request.');
        if (duplicateNativeNames)
            saveBlockers.push('Give every selected API request a unique script name.');
        for (const finding of unacknowledgedReviewFindings.slice(0, MAX_DETAILED_REVIEW_FINDING_BLOCKERS)) {
            saveBlockers.push(finding.leftOut
                ? `Review ${finding.sourcePath}: ${finding.message} Choose whether to put it back or leave it out under Review-gated conversions.`
                : `Review ${finding.sourcePath}: ${finding.message} Acknowledge this finding under Review-gated conversions.`);
        }
        if (unacknowledgedReviewFindings.length > MAX_DETAILED_REVIEW_FINDING_BLOCKERS) {
            saveBlockers.push(`${unacknowledgedReviewFindings.length - MAX_DETAILED_REVIEW_FINDING_BLOCKERS} additional review-gated conversion findings require acknowledgement. Use the paginated Review-gated conversions section for each finding's context and resolution.`);
        }
        if (nativeIdentityError)
            saveBlockers.push(nativeIdentityError);
    }
    const canCommit = Boolean(inspection) && saveBlockers.length === 0;
    const commitActionLabel = `Save ${selectedNativeCandidates.length} draft${selectedNativeCandidates.length === 1 ? '' : 's'}`;
    const commitButtonLabel = loading ? 'Saving…' : commitActionLabel;
    useEffect(() => {
        if (!sourceMigrationAvailable)
            setMigrateSecrets(false);
    }, [sourceMigrationAvailable]);
    const touchedInputIdsRef = useRef(new Set<string>());
    const handleInputBindingsChange = useCallback((next: Record<string, BrunoInputBinding>) => {
        setInputBindings(previous => {
            const ids = new Set([...Object.keys(previous), ...Object.keys(next)]);
            for (const id of ids) {
                if (JSON.stringify(previous[id]) !== JSON.stringify(next[id])) {
                    touchedInputIdsRef.current.add(id);
                }
            }
            return next;
        });
    }, []);
    useEffect(() => {
        // Candidate IDs are derived from one specific inspection. Carrying a
        // selection into a new session would send IDs the server cannot re-derive.
        // A re-import starts from how the scripts it updates supplied each input.
        touchedInputIdsRef.current = new Set();
        const previous = Object.entries(inspection?.previous_inputs || {});
        const candidatesById = new Map((inspection?.shared_values?.candidates || []).map(candidate => [candidate.id, candidate]));
        setSharedValueSelections(Object.fromEntries(previous
            .filter(([, input]) => input.mode === 'value' && input.value)
            .map(([id, input]) => [id, input.value!])));
        const chosenSecrets: string[] = [];
        setInputBindings(Object.fromEntries(previous.flatMap(([id, input]): Array<[string, BrunoInputBinding]> => {
            if (input.mode === 'data' || input.mode === 'generated') {
                return [[id, { mode: input.mode, alias: input.alias, column: input.column, generator: input.generator, digits: input.digits }]];
            }
            if (input.mode === 'secret') {
                const candidate = candidatesById.get(id);
                const variable = candidate?.source_variable || candidate?.name || id;
                const secret = secretNameFromReference(input.reference)
                    || unusedSecretName(suggestedInputSecretName(variable) || 'SECRET_VALUE', [...projectSecretsRef.current, ...chosenSecrets]);
                chosenSecrets.push(secret);
                return [[id, { mode: 'secret', secret }]];
            }
            return [];
        })));
        setGeneratedValueChoices({});
    }, [inspection?.import_session_id, inspection?.previous_inputs, inspection?.shared_values]);
    useEffect(() => {
        const previousEntries = Object.entries(inspection?.previous_inputs || {})
            .filter(([id, input]) => !touchedInputIdsRef.current.has(id) && input?.mode === 'secret' && !secretNameFromReference(input.reference));
        if (previousEntries.length === 0)
            return;
        const candidatesById = new Map((inspection?.shared_values?.candidates || []).map(candidate => [candidate.id, candidate]));
        const fallbackIds = new Set(previousEntries.map(([id]) => id));
        setInputBindings(currentBindings => {
            const chosenSecrets = Object.entries(currentBindings)
                .flatMap(([id, binding]) => !fallbackIds.has(id) && binding.mode === 'secret' && binding.secret ? [binding.secret] : []);
            let next: Record<string, BrunoInputBinding> | null = null;
            for (const [id] of previousEntries) {
                const current = currentBindings[id];
                if (current?.mode !== 'secret')
                    continue;
                const candidate = candidatesById.get(id);
                const variable = candidate?.source_variable || candidate?.name || id;
                const desired = unusedSecretName(
                    suggestedInputSecretName(variable) || 'SECRET_VALUE',
                    [...projectSecrets, ...chosenSecrets],
                );
                chosenSecrets.push(desired);
                if (current.secret !== desired) {
                    next ??= { ...currentBindings };
                    next[id] = { mode: 'secret', secret: desired };
                }
            }
            return next ?? currentBindings;
        });
    }, [inspection?.import_session_id, inspection?.previous_inputs, inspection?.shared_values, projectSecrets]);
    useEffect(() => {
        setProtectedSessionNow(Date.now());
        if (!Number.isFinite(protectedSessionExpiry))
            return;
        const remaining = protectedSessionExpiry - Date.now();
        if (remaining <= 0)
            return;
        const timeout = window.setTimeout(() => setProtectedSessionNow(Date.now()), Math.min(remaining, 2147483647));
        return () => window.clearTimeout(timeout);
    }, [inspection?.import_session_id, protectedSessionExpiry]);
    const selectFiles = (next: File[]): boolean => {
        const usable = filterUsableBrunoFiles(next);
        if (next.length > 0 && usable.length === 0) {
            setSourceDropError('Nothing to import was found there. Drop a collection folder with its files, an archive or a request file.');
            return false;
        }
        if (usable.length > 0) {
            const sizeCheck = validateImportFilesTotalSize('bruno', usable, 'Bruno source bundle');
            if (!sizeCheck.ok) {
                setSourceDropError(sizeCheck.message);
                return false;
            }
        }
        advanceSourceGeneration();
        setFiles(usable);
        folderNameEditedRef.current = false;
        setNewFolderName(suggestedBrunoFolderName(usable));
        setFolderCreateError('');
        setInspection(null);
        setCommitted(null);
        setPreparedSecrets(null);
        setMigrateSecrets(false);
        secretBindingsRef.current = {};
        setError('');
        setNotice('');
        setSelectedCandidateIds([]);
        setNativeNameOverrides({});
        setAcknowledgedFindingIds([]);
        setNativeSaveModes({});
        setHeaderRepairs({});
        return true;
    };
    // In the desktop app the shell turns off the page's own drops, so a folder,
    // archive or request file dropped on the source card arrives as native
    // paths and is read through the bridge.
    const sourceDropRef = useRef<HTMLElement>(null);
    const desktopDrop = isDesktopSurface();
    const [sourceDragOver, setSourceDragOver] = useState(false);
    const selectFilesRef = useRef(selectFiles);
    selectFilesRef.current = selectFiles;
    // The source card also shows the inspection of what it holds, in the words of
    // the Inspect button (which reads the same busy flag), on every surface.
    const { phase: sourceDropPhase, label: sourceDropLabel, hostClassName: sourceDropHostClassName, begin: beginSourceDrop, succeed: succeedSourceDrop, fail: failSourceDrop } = useDropIngestFeedback({
        workingLabel: loading && inspecting && files.length > 0 ? describeWorking('Inspecting', countLabel(files.length, 'file')) : undefined,
    });
    const sourceDropSequenceRef = useRef(0);
    const runSourceDrop = useCallback((
        beginLabel: string | undefined,
        loadDropped: () => Promise<File[]>,
        formatError: (cause: unknown) => string,
    ) => {
        // Only the latest drop applies, and only if nothing else happened to
        // the source while it was read: a pick, Clear, a project switch, or an
        // inspection or save started (whose result it would replace).
        const drop = ++sourceDropSequenceRef.current;
        const generation = sourceGenerationRef.current;
        const operation = sourceOperationRef.current;
        const current = () => {
            if (!mountedRef.current || drop !== sourceDropSequenceRef.current)
                return false;
            if (sourceGenerationRef.current === generation && sourceOperationRef.current === operation)
                return true;
            failSourceDrop();
            return false;
        };
        setSourceDropError('');
        beginSourceDrop(beginLabel);
        void loadDropped().then(dropped => {
            if (!current())
                return;
            if (dropped.length > 0) {
                const usableCount = filterUsableBrunoFiles(dropped).length;
                if (selectFilesRef.current(dropped)) {
                    succeedSourceDrop(describeAccepted(usableCount));
                }
                else {
                    failSourceDrop();
                }
                return;
            }
            failSourceDrop();
            setSourceDropError('Nothing to import was found there. Drop a collection folder with its files, an archive or a request file.');
        }).catch(cause => {
            if (!current())
                return;
            failSourceDrop();
            setSourceDropError(formatError(cause));
        });
    }, [beginSourceDrop, succeedSourceDrop, failSourceDrop]);
    const handleNativeSourceDrop = useCallback((paths: string[]) => {
        runSourceDrop(
            paths.length > 1 ? `Reading ${paths.length} dropped items…` : 'Reading the dropped item…',
            () => filesFromDroppedEntries(paths, BRUNO_DROP_ARCHIVE_EXTENSIONS),
            nativeFileReadErrorMessage,
        );
    }, [runSourceDrop]);
    useDesktopFileDrop(sourceDropRef, handleNativeSourceDrop, desktopDrop && !loading);
    const handleHtmlSourceDrop = (event: React.DragEvent<HTMLElement>) => {
        event.preventDefault();
        setSourceDragOver(false);
        if (desktopDrop || loading)
            return;
        const dataTransfer = event.dataTransfer;
        const hasEntries = Array.from(dataTransfer?.items || []).some(item => item.kind === 'file');
        const fallbackFiles = Array.from(dataTransfer?.files || []);
        if (!hasEntries && fallbackFiles.length === 0)
            return;
        runSourceDrop(
            undefined,
            () => readDroppedImportSources(dataTransfer).then(({ files: droppedFiles, folders }) => [...droppedFiles, ...folders.flat()]),
            cause => cause instanceof Error ? cause.message : 'The dropped files could not be read.',
        );
    };
    const createDestinationFolder = async (): Promise<string | undefined> => {
        const folderName = newFolderName.trim();
        const sourceProjectId = sourceProjectIdRef.current;
        if (!sourceProjectId || !folderName || creatingFolder || folderCreationAccess !== 'allowed')
            return undefined;
        const requestID = folderCreateRequestRef.current + 1;
        folderCreateRequestRef.current = requestID;
        setCreatingFolder(true);
        setFolderCreateError('');
        try {
            const created = await api.createFolder(sourceProjectId, {
                name: folderName,
                category: 'scripts',
            });
            if (!mountedRef.current || sourceProjectIdRef.current !== sourceProjectId || folderCreateRequestRef.current !== requestID)
                return undefined;
            setFolders(previous => previous.some(folder => folder.id === created.id)
                ? previous
                : [...previous, created]);
            selectDestinationFolder(created.id);
            setNotice(`Created and selected script folder “${created.name}”.`);
            return created.id;
        }
        catch (cause) {
            if (mountedRef.current && sourceProjectIdRef.current === sourceProjectId && folderCreateRequestRef.current === requestID) {
                if (cause instanceof ApiError && cause.status === 403) {
                    setFolderCreationAccess('denied');
                    setFolderCreateError(FOLDER_CREATION_DENIED_MESSAGE);
                }
                else {
                    setFolderCreateError(getErrorMessage(cause, 'Unable to create the destination folder.'));
                }
            }
        }
        finally {
            if (mountedRef.current && sourceProjectIdRef.current === sourceProjectId && folderCreateRequestRef.current === requestID) {
                setCreatingFolder(false);
            }
        }
        return undefined;
    };
    const inspect = async () => {
        if (!projectId || files.length === 0)
            return;
        const sourceRequestGeneration = advanceSourceGeneration();
        sourceOperationRef.current += 1;
        const sourceProjectId = sourceProjectIdRef.current;
        const requestIsCurrent = () => mountedRef.current
            && sourceGenerationRef.current === sourceRequestGeneration
            && sourceProjectIdRef.current === sourceProjectId;
        setLoading(true);
        setInspecting(true);
        setError('');
        setNotice('');
        setCommitted(null);
        setPreparedSecrets(null);
        setMigrateSecrets(false);
        try {
            const response = await api.inspectBrunoImport(files, {
                project_id: projectId,
                output_mode: outputMode,
            });
            if (!requestIsCurrent())
                return;
            setInspection(response);
            const collection = response.result.collection;
            if (collection?.name_declared && collection.name.trim() && !folderNameEditedRef.current)
                setNewFolderName(collection.name.trim());
            setSetupOpen(false);
            setApiSearch('');
            setApiFilter('all');
            setNativeCandidateLimit(NATIVE_CANDIDATE_PAGE_SIZE);
            // The protected Bruno session already contains the operator-authored
            // runtime values. A suggested logical name is review information, not an
            // implicit instruction to replace that value with an unconfigured secret
            // reference. Only the credential review's explicit selections populate
            // this map before commit.
            secretBindingsRef.current = {};
            const candidates = response.result.output_mode === 'native_requests' ? response.result.scripts : [];
            setSelectedCandidateIds(candidates.map(candidate => candidate.candidate_id));
            // Keep overrides sparse. Initial names already live on each candidate;
            // copying all of them would make every edit clone an object as large as
            // the imported collection.
            setNativeNameOverrides({});
            setAcknowledgedFindingIds([]);
            setNativeSaveModes({});
            setHeaderRepairs({});
            const identityError = nativeCandidateIdentityError(candidates);
            if (identityError) {
                setError(identityError);
                setNotice('');
            }
            else {
                setNotice(`${candidates.length} API request${candidates.length === 1 ? '' : 's'} found → ${candidates.length} native script${candidates.length === 1 ? '' : 's'}.`);
            }
        }
        catch (cause) {
            if (requestIsCurrent())
                setError(getErrorMessage(cause, 'Unable to inspect the Bruno source.'));
        }
        finally {
            if (requestIsCurrent())
                setLoading(false);
        }
    };
    const commit = async () => {
        if (!inspection || !projectId || !canCommit)
            return;
        const sourceRequestGeneration = sourceGenerationRef.current;
        const sourceProjectId = sourceProjectIdRef.current;
        const sourceImportSessionId = inspection.import_session_id;
        const requestIsCurrent = () => mountedRef.current
            && sourceGenerationRef.current === sourceRequestGeneration
            && sourceProjectIdRef.current === sourceProjectId
            && inspectionRef.current?.import_session_id === sourceImportSessionId;
        sourceOperationRef.current += 1;
        setLoading(true);
        setInspecting(false);
        setError('');
        try {
            if (requirements.length > 0) {
                if (!credentialReviewRef.current)
                    throw new Error('Credential preparation is unavailable.');
                const committedCredentials = await credentialReviewRef.current.commit();
                if (!committedCredentials)
                    return;
            }
            if (!requestIsCurrent())
                return;
            const folderId = !nativeCreatesScripts
                ? undefined
                : destinationFolderId || (autoCreateFolderName ? await createDestinationFolder() : undefined);
            if (!requestIsCurrent())
                return;
            if (nativeCreatesScripts && !folderId) {
                setError(`The script folder “${autoCreateFolderName}” could not be created, so nothing was saved. See Native HTTP conversion for details.`);
                return;
            }
            const parameterizationSelections = brunoGeneratedValueSelections(generatedValueGroups, generatedValueChoices);
            // An unfinished binding leaves its input unsupplied, as a blank value does.
            const completeInputBindings = Object.fromEntries(Object.entries(inputBindings)
                .filter(([id, binding]) => brunoInputBindingComplete(binding) && !sharedValueSelections[id]?.trim()));
            const runtimeSettings = Object.fromEntries(selectedNativeCandidates
                .map(candidate => [candidate.candidate_id, Object.values(reviewedRuntime[candidate.candidate_id]?.changes ?? {})] as const)
                .filter(([, changes]) => changes.length > 0));
            const response = await api.commitBrunoImport({
                project_id: projectId,
                import_session_id: inspection.import_session_id,
                mode: 'create_native_batch',
                ...(folderId ? { folder_id: folderId } : {}),
                candidate_ids: selectedNativeCandidates.map(candidate => candidate.candidate_id),
                name_overrides: Object.fromEntries(selectedNativeCandidates.map(candidate => [
                    candidate.candidate_id,
                    nativeScriptName(candidate),
                ])),
                ...(selectedNativeUpdates.length > 0
                    ? {
                        update_targets: Object.fromEntries(selectedNativeUpdates.map(candidate => [candidate.candidate_id, {
                                script_id: candidate.existing_script!.script_id,
                                expected_updated_at: candidate.existing_script!.updated_at,
                            }])),
                    }
                    : {}),
                ...(Object.keys(selectedHeaderRepairs).length > 0 ? { header_repairs: selectedHeaderRepairs } : {}),
                migrate_secrets: migrateSecrets,
                secret_bindings: Object.fromEntries(requirements
                    .filter(requirement => secretBindingsRef.current[requirement.id])
                    .map(requirement => [requirement.id, secretBindingsRef.current[requirement.id]])),
                acknowledged_finding_ids: nativeReviewFindingIds.filter(id => !selectedHeaderRepairs[id]),
                ...(Object.keys(sharedValueSelections).length > 0
                    ? { shared_values: sharedValueSelections }
                    : {}),
                ...(Object.keys(parameterizationSelections).length > 0
                    ? { parameterization_selections: parameterizationSelections }
                    : {}),
                ...(Object.keys(completeInputBindings).length > 0
                    ? { input_bindings: completeInputBindings }
                    : {}),
                ...(Object.keys(runtimeSettings).length > 0
                    ? { runtime_settings: runtimeSettings }
                    : {}),
            });
            const importedScripts = validatedNativeCommitScripts(response, selectedNativeCandidates, Object.fromEntries(selectedNativeUpdates.map(candidate => [candidate.candidate_id, candidate.existing_script!.script_id])));
            if (!requestIsCurrent()) {
                // The commit endpoint is the durable boundary. Back/project changes
                // must prevent navigation, but cannot make the confirmed batch or
                // confirmed native scripts disappear from the library until a manual refresh.
                onImported?.({
                    scripts: importedScripts,
                    ...(response.warnings?.length ? { warnings: response.warnings } : {}),
                    stayInImportReview: true,
                });
                return;
            }
            setMigrateSecrets(false);
            setPreparedSecrets(null);
            secretBindingsRef.current = {};
            scenario.reset();
            setCommitted(response);
            {
                const updatedCount = response.updated_script_ids?.length ?? 0;
                const createdCount = importedScripts!.length - updatedCount;
                const savedParts = [
                    createdCount > 0 ? `${createdCount} native APEX script${createdCount === 1 ? '' : 's'} created${destinationFolderId ? '' : ` in the new folder “${autoCreateFolderName}”`}` : '',
                    updatedCount > 0 ? `${updatedCount} existing script${updatedCount === 1 ? '' : 's'} updated as a new version` : '',
                ].filter(Boolean);
                setNotice(`${savedParts.join(' and ')}. The batch was saved atomically.${importWarningsText(response.warnings)}`);
                onImported?.({ scripts: importedScripts!, ...(response.warnings?.length ? { warnings: response.warnings } : {}), stayInImportReview: true });
            }
        }
        catch (cause) {
            if (requestIsCurrent()) {
                const sourceSessionFailure = getSourceSecretSessionFailureMetadata(cause);
                if (migrateSecrets && sourceSessionFailure.retained) {
                    // Native Bruno migration and script persistence share an import session.
                    // Provider writes can survive while the server restores that session
                    // specifically so the identical reviewed batch can be retried.
                    setError(formatSourceSecretSessionFailure(cause));
                }
                else if (migrateSecrets && (sourceSessionFailure.consumed || sourceSessionFailure.manualConfigurationRequired)) {
                    // The server reports only logical names here. Clear the consumed
                    // import session and require a fresh inspection; never retain or
                    // reconstruct any source credential material in the browser.
                    setMigrateSecrets(false);
                    setInspection(null);
                    setPreparedSecrets(null);
                    secretBindingsRef.current = {};
                    setError(`${formatSourceSecretSessionFailure(cause)} Re-inspect the Bruno source to continue the script import.`);
                }
                else {
                    setError(getErrorMessage(cause, 'Unable to commit the Bruno import.'));
                }
            }
        }
        finally {
            if (requestIsCurrent())
                setLoading(false);
        }
    };
    const applyCredentialBindings = (bindings: SecretBindingSelection[]) => {
        const next = Object.fromEntries(bindings.map(binding => [binding.requirement_id, binding.secret_name]));
        secretBindingsRef.current = next;
    };
    // After a save the credential review is gone, so closing Secrets re-checks
    // the secrets the saved scripts still lacked.
    const refreshSecretsStillUnset = () => {
        const receipt = committed;
        const names = secretsStillUnset;
        if (!projectId || !receipt || !names || names.length === 0)
            return;
        void api.getProjectSecretStatuses(projectId, names).then(response => {
            if (!mountedRef.current)
                return;
            const configured = new Set(response.secrets.filter(secret => secret.configured).map(secret => secret.name));
            setRechecked({ receipt, names: names.filter(name => !configured.has(name)) });
        }).catch(() => undefined);
    };
    const handleProjectSecretsConfigured = useCallback((names: readonly string[]) => {
        if (names.length > 0) {
            setConfiguredCredentialReviewIdentity(credentialReviewIdentity);
            setProjectSecretsReloadSeq(previous => previous + 1);
        }
    }, [credentialReviewIdentity]);
    const close = () => {
        advanceSourceGeneration();
        setLoading(false);
        onClose?.();
    };
    const sortNativeCandidates = (key: NativeCandidateSortKey) => {
        setNativeCandidateLimit(NATIVE_CANDIDATE_PAGE_SIZE);
        setNativeCandidateSort(previous => previous.key === key
            ? { key, direction: previous.direction === 'asc' ? 'desc' : 'asc' }
            : { key, direction: 'asc' });
    };
    const sortableHeader = (label: string, key: NativeCandidateSortKey) => {
        const active = nativeCandidateSort.key === key;
        const indicator = active ? (nativeCandidateSort.direction === 'asc' ? ' ▲' : ' ▼') : '';
        return (<button type="button" className="bruno-sort-button" aria-label={`Sort by ${label}`} aria-pressed={active} onClick={() => sortNativeCandidates(key)}>
        {label}{indicator}
      </button>);
    };
    usePublishImportReviewRail(
        'host',
        offloadToRail && inspection
            ? {
                active: true,
                activeReviewTab: activeInspectionTab,
                readiness: {
                    tone: committed
                        ? 'ready'
                        : replayBlocked || !canCommit
                            ? 'warning'
                            : 'ready',
                    headline: committed
                        ? 'Batch saved to script library'
                        : canCommit
                            ? 'Ready for atomic draft save'
                            : `${countLabel(saveBlockers.length, 'requirement')} before save`,
                    summaryText: `${selectedNativeCandidates.length} of ${countLabel(nativeCandidates.length, 'API')} selected · Replay: ${protectedSessionExpired ? 'Session expired' : replayBlocked ? 'Blocked' : 'Ready for validation'}`,
                    blockers: readiness.findingsToResolve,
                    credentialsToConfigure: readiness.secretsNotConfigured,
                    requiredDataCount: readiness.inputsUnresolved,
                    onSelectReview: () => goToReviewTab('review'),
                    onSelectCredentials: () => goToReviewTab('credentials'),
                    onSelectData: () => goToReviewTab('data'),
                },
                sessionExpiry: protectedSessionLabel && !committed
                    ? {
                        label: protectedSessionLabel,
                        expired: protectedSessionExpired,
                    }
                    : undefined,
                destination: (
                    <p className="import-review-rail-dest-summary">{readiness.destination}</p>
                ),
                saveDisabledReason: !committed && !canCommit && saveBlockers.length > 0
                    ? saveBlockers[0]
                    : null,
                referenceSection: {
                    extraContent: (
                        <div className="import-review-rail-bruno-meta">
                            <p><strong>{inspection.result.collection.name}</strong> · {formatBytes(inspection.result.manifest.total_bytes)}</p>
                            <p>Fidelity: {inspection.result.fidelity.status} · Compatibility: {inspection.result.fidelity.compatibility}</p>
                            {conversionLimits.length > 0 && (
                                <p>Limits: {conversionLimits.join(', ')}</p>
                            )}
                        </div>
                    ),
                },
            }
            : null,
        [
            offloadToRail,
            Boolean(inspection),
            activeInspectionTab,
            Boolean(committed),
            replayBlocked,
            canCommit,
            saveBlockers.length,
            saveBlockers[0],
            selectedNativeCandidates.length,
            nativeCandidates.length,
            protectedSessionExpired,
            protectedSessionLabel,
            readiness.findingsToResolve,
            readiness.secretsNotConfigured,
            readiness.inputsUnresolved,
            readiness.destination,
            inspection?.result.collection.name,
            inspection?.result.manifest.total_bytes,
            inspection?.result.fidelity.status,
            inspection?.result.fidelity.compatibility,
            conversionLimits.join(','),
        ],
    );

    const saveConfirmationNode = (
      <ImportSaveConfirmation
        result={committed ? { scripts: committed.scripts.map(storedScriptFromDefinition), ...(committed.warnings?.length ? { warnings: committed.warnings } : {}), ...(committed.script_warnings ? { scriptWarnings: committed.script_warnings } : {}) } : null}
        recentName={inspection?.result.collection.name || undefined}
        onImportMore={() => { selectFiles([]); fileInputRef.current?.click(); }}
        onOpen={saved => onImported?.(saved)}
        disabled={operationBusy}
        onCreateScenario={scenario.available && committed ? () => void scenario.create(inspection?.result.collection.name || 'Imported Bruno collection', committed.scripts.map(storedScriptFromDefinition)) : undefined}
        scenarioBusy={scenario.busy}
        scenarioError={committed ? scenario.errorFor(committed.scripts.map(storedScriptFromDefinition)) : ''}
      />
    );

    return (<div className="bruno-import">
      {offloadToRail && saveConfirmationNode}
      <header className="bruno-import-header">
        <div>
          {(!offloadToRail || !inspection) && <span className="bruno-kicker">{'Native API conversion'}</span>}
          <h2 className={hasTopbar ? 'sr-only' : undefined}>{importSourceName('bruno')}</h2>
          {(!offloadToRail || !inspection) && (
            <p>{'Convert every HTTP API in an OpenCollection YAML folder into its own native APEX script.'}</p>
          )}
        </div>
        {onClose && <button className="btn btn-secondary" onClick={close}>Back</button>}
      </header>

      {(!offloadToRail || !inspection) && (
        <ImportWorkflowGuide stage={committed ? 'saved' : inspection ? 'review' : 'source'}/>
      )}

      {protectedSessionLabel && !committed && (!offloadToRail || !railHost.reviewPanelVisible || protectedSessionExpired) && (<div className={`bruno-preflight ${protectedSessionExpired ? 'warning' : ''}`} role={protectedSessionExpired ? 'alert' : 'status'}>
          {protectedSessionLabel}
        </div>)}

      {error && (!inspection || committed) && <div className="settings-error" role="alert">{error}</div>}
      {notice && <div className="settings-notice" role="status">{notice}</div>}
      {!projectId && <div className="settings-error">Select a project before importing Bruno source.</div>}

      {inspection && <div className="bruno-card bruno-setup-summary">
        <strong>{inspection.result.collection.name} · {countLabel(nativeCandidates.length, 'request')}{skippedFileTotal > 0 ? ` · ${countLabel(skippedFileTotal, 'file')} skipped` : ''}</strong>
        <span>Destination: {readiness.destination}</span>
        <button className="btn btn-secondary" type="button" aria-expanded={setupOpen} onClick={() => setSetupOpen(value => !value)}>Change source or destination</button>
      </div>}
      <div hidden={!!inspection && !setupOpen}>
      {inspection && <p role="note">Changing the source replaces this inspection and resets unsaved review choices. Re-inspection creates a new session.</p>}
      <section
        className={`bruno-card ${sourceDropHostClassName}${sourceDragOver ? ' drag-over' : ''}`}
        ref={sourceDropRef}
        style={desktopDrop ? ({ '--wails-drop-target': 'drop' } as CSSProperties) : undefined}
        onDragOver={event => {
          if (desktopDrop || loading) return;
          if (!Array.from(event.dataTransfer?.types || []).includes('Files')) return;
          event.preventDefault();
          if (!sourceDragOver) setSourceDragOver(true);
        }}
        onDragLeave={event => {
          if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return;
          setSourceDragOver(false);
        }}
        onDrop={handleHtmlSourceDrop}
      >
        <DropIngestOverlay phase={sourceDropPhase} label={sourceDropLabel}/>
        <div className="bruno-card-heading">
          <div>
            <h3>1. Source bundle</h3>
            <p>Choose a complete collection directory, deterministic archive, or standalone request file, or drop one here.</p>
          </div>
          {files.length > 0 && <span className="bruno-stat">{files.length} file{files.length === 1 ? '' : 's'} · {formatBytes(selectedBytes)}</span>}
        </div>
        {sourceDropError && <div className="settings-error" role="alert">{sourceDropError}</div>}
        <div className="bruno-source-actions" data-help-topic="import.bruno_source">
          <button className="btn btn-secondary" disabled={loading} onClick={() => fileInputRef.current?.click()}>Choose files or archive</button>
          <button className="btn btn-secondary" disabled={loading} onClick={() => directoryInputRef.current?.click()}>Choose collection directory</button>
          {files.length > 0 && <button className="btn btn-ghost" disabled={loading} onClick={() => selectFiles([])}>Clear</button>}
        </div>
        <input ref={fileInputRef} hidden disabled={loading} multiple type="file" accept=".bru,.BRU,.yml,.YML,.yaml,.YAML,.json,.JSON,.env,.ENV,.js,.JS,.ts,.TS,.zip,.ZIP,.tar,.TAR,.gz,.GZ,.tgz,.TGZ,application/zip,application/gzip,text/yaml,application/yaml,application/json,text/plain" onChange={event => selectFiles(Array.from(event.target.files || []))}/>
        <input ref={directoryInputRef} hidden disabled={loading} multiple type="file" onChange={event => selectFiles(Array.from(event.target.files || []))}/>
        {inspection
            ? (<div className="bruno-source-requests">
                <strong>Requests in {inspection.result.collection.name}</strong>
                <CollectionTree items={inspection.result.collection.items}/>
                <SkippedFilesList files={skippedFiles} total={skippedFileTotal}/>
              </div>)
            : files.length > 0 && (<div className="bruno-file-list">
            {files.slice(0, 12).map((file, index) => (<span key={`${safeBrunoLogicalPath(file)}-${index}`}>{safeBrunoLogicalPath(file)}</span>))}
            {files.length > 12 && <span>+ {files.length - 12} more</span>}
          </div>)}
      </section>

      <section className="bruno-card">
        <div className="bruno-card-heading">
          <div>
            <h3>2. Native HTTP conversion</h3>
            <p>{'Create one native HTTP script per API and save the selected batch to one destination.'}</p>
          </div>
        </div>
        {destinationFolderManagedExternally && <div ref={externalDestinationRef}>{externalDestination}</div>}
        {!destinationFolderManagedExternally && (<>
            <div className="bruno-options-grid">
              <label>
                <span>Destination folder</span>
                <select id="bruno-destination-folder" aria-describedby={destinationFolderOptions.length === 0 ? 'bruno-folder-empty-guidance' : undefined} aria-busy={folderLoading || undefined} disabled={loading || folderLoading || Boolean(folderLoadError) || creatingFolder || (destinationFolderOptions.length === 0)} value={destinationFolderId} onChange={event => selectDestinationFolder(event.target.value)}>
                  <option value="" disabled={true}>
                    {autoCreateFolderName ? `New folder “${autoCreateFolderName}” (created on save)` : 'Select a script folder…'}
                  </option>
                  {destinationFolderOptions.map(({ folder, label }) => (<option key={folder.id} value={folder.id}>{label}</option>))}
                </select>
              </label>
            </div>
            {folderLoading && (<div className="bruno-preflight" role="status">Loading destination folders…</div>)}
            {folderSelectionWarning && (<div className="bruno-preflight warning" role="alert">{folderSelectionWarning}</div>)}
            {destinationFolderOptions.length === 0 && !folderLoading && !folderLoadError && (<div id="bruno-folder-empty-guidance" className="bruno-preflight warning" role="status">
                {folderCreationAccess === 'allowed'
                    ? 'No script folders exist in this project yet. Saving creates the folder named below, or create it now.'
                    : 'No script folders exist in this project. Native import creates one script per API and requires an existing destination folder before saving.'}
              </div>)}
            {folderCreationAccess === 'allowed' ? (<div className="bruno-folder-create">
                <label>
                  <span>New script folder name</span>
                  <input value={newFolderName} disabled={loading || creatingFolder || !projectId} onChange={event => {
                    folderNameEditedRef.current = true;
                    setNewFolderName(event.target.value);
                    setFolderCreateError('');
                }} placeholder="Imported Bruno APIs"/>
                </label>
                <button className="btn btn-secondary" disabled={loading || creatingFolder || !projectId || newFolderName.trim() === ''} onClick={() => void createDestinationFolder()}>
                  {creatingFolder ? 'Creating folder…' : 'Create and select folder'}
                </button>
              </div>) : destinationFolderOptions.length === 0 && !folderCreateError ? (<div className="bruno-folder-permission" role="status">
                {folderCreationAccess === 'checking'
                    ? 'Checking whether this session can create project folders…'
                    : folderCreationAccess === 'denied'
                        ? FOLDER_CREATION_DENIED_MESSAGE
                        : 'Folder-creation permission could not be verified. Refresh the page, select an existing folder, or ask a Project Administrator to create one.'}
              </div>) : null}
            {folderCreateError && <div className="bruno-preflight warning" role="alert">{folderCreateError}</div>}
            {folderLoadError && (<div className="bruno-preflight warning" role="alert">
                {folderLoadError}{' '}
                <button className="btn btn-ghost" disabled={loading || folderLoading} onClick={() => setFolderReloadToken(value => value + 1)}>
                  Retry
                </button>
              </div>)}
          </>)}
        {importDisabled && (<div className="bruno-preflight warning" role="alert">
            Bruno import is disabled by an operator.
          </div>)}
        {sourceRetentionUnavailable && (<div className="bruno-preflight warning" role="alert">
            {sourceRetentionMessage}
          </div>)}
        {sourceRetentionAdvisory && (<div className="bruno-preflight" role="status">
            {sourceRetentionAdvisory}
          </div>)}

        <button className="btn btn-primary" disabled={!canInspect} onClick={() => void inspect()}>
          {loading ? 'Inspecting…' : inspection ? 'Re-inspect source' : 'Inspect & review'}
        </button>
      </section>

      </div>
      {inspection && (<>
          {(<>
              <section className="bruno-card bruno-readiness" aria-label="Import readiness">
                <div className="bruno-readiness-status" role="status"><strong>{selectedNativeCandidates.length} of {countLabel(nativeCandidates.length, 'API')} selected</strong><span>Save: {committed ? 'Saved' : canCommit ? 'Ready for draft save' : `${saveBlockers.length} ${saveBlockers.length === 1 ? 'requirement remains' : 'requirements remain'}`}</span><span>Replay: {protectedSessionExpired ? 'Session expired — re-inspect source' : selectedNativeCandidates.length === 0 ? 'Select APIs to assess' : replayBlocked ? 'Blocked' : readiness.secretsUnknown ? 'Check project secrets' : 'Ready for controlled validation'}</span>{!committed && (previouslyImportedCount > 0 || pathOnlyMatchCount > 0) && <span>{[
                        previouslyImportedCount > 0 ? `Already imported: ${previouslyImportedCount}` : '',
                        pathOnlyMatchCount > 0 ? `Path-only matches: ${pathOnlyMatchCount}` : '',
                        selectedNativeUpdates.length > 0
                            ? `${selectedNativeUpdates.length} will be updated as a new version`
                            : selectedNativeCandidates.length > 0 ? 'Selected APIs are saved as new scripts' : '',
                        editedNativeUpdateCount > 0 ? `${editedNativeUpdateCount} changed since import` : '',
                    ].filter(Boolean).join(' · ')}</span>}</div>
                <div className="bruno-readiness-actions" aria-label="Review actions"><button type="button" className="btn btn-secondary" onClick={() => { setSetupOpen(true); requestAnimationFrame(() => (destinationFolderManagedExternally ? externalDestinationRef.current?.querySelector<HTMLElement>('select, input, button') : document.getElementById('bruno-destination-folder'))?.focus()); }}>Choose destination</button><button type="button" className="btn btn-secondary" onClick={() => goToReviewTab('source_apis')}>Select APIs</button>{readiness.findingsToResolve > 0 && <button type="button" className="btn btn-secondary" onClick={() => goToReviewTab('import')}>Review {countLabel(readiness.findingsToResolve, 'conversion')}</button>}{(readiness.secretsNotConfigured > 0 || readiness.credentialsPending || readiness.secretsUnknown) && <button type="button" className="btn btn-secondary" onClick={() => goToReviewTab('credentials')}>Credentials: {readiness.credentialsPending ? 'review pending' : readiness.secretsUnknown ? 'check project secrets' : `${readiness.secretsNotConfigured} not configured`}</button>}{readiness.inputsUnresolved > 0 && <button type="button" className="btn btn-secondary" onClick={() => goToReviewTab('data')}>Inputs: {readiness.inputsUnresolved} unresolved</button>}</div>
              </section>
              <button type="button" className="btn btn-secondary" id="bruno-api-selection-toggle" aria-expanded={apiSelectionOpen} aria-controls="bruno-api-selection" onClick={() => setAPISelectionOpen(value => !value)}>APIs ({selectedNativeCandidates.length} selected) — {apiSelectionOpen ? 'hide selection' : 'change selection'}</button>
              <section className="bruno-tab-panel" id="bruno-api-selection" tabIndex={-1} aria-label="API selection" hidden={!apiSelectionOpen}>
                  <article className="bruno-card bruno-native-review">
                    <div className="bruno-card-heading">
                      <div>
                        <h3>{nativeCandidates.length} API request{nativeCandidates.length === 1 ? '' : 's'} found → {nativeCandidates.length} native script{nativeCandidates.length === 1 ? '' : 's'}</h3>
                        <p>Scripts stay in deterministic Bruno sequence/path order and will be committed as one atomic batch.</p>
                        {!committed && existingMatchSummary && <p role="status">{existingMatchSummary} {selectedNativeUpdates.length > 0
                        ? `${selectedNativeUpdates.length} will be updated as a new version; choose Create a copy or Skip on any row.`
                        : 'To update an earlier script instead, choose Update existing on its row.'}{editedNativeUpdateCount > 0 ? ` ${editedNativeUpdateCount} of those changed after import; updating replaces their steps and settings but keeps their names and folders.` : ''}</p>}
                      </div>
                      <label className="bruno-select-all">
                        <input type="checkbox" disabled={loading || nativeCandidates.length === 0} ref={node => {
                    if (node)
                        node.indeterminate = someNativeCandidatesSelected;
                }} aria-checked={someNativeCandidatesSelected ? 'mixed' : undefined} checked={allNativeCandidatesSelected} onChange={event => {
                    setCredentialDestinationState({});
                    setNativeFindingPage(0);
                    setSelectedCandidateIds(event.target.checked
                        ? nativeCandidates.map(candidate => candidate.candidate_id)
                        : []);
                }}/>
                        Select all
                      </label>
                    </div>
                    <div className="bruno-review-toolbar"><label>Find API<input type="search" autoComplete="off" value={apiSearch} onChange={event => { setApiSearch(event.target.value); setNativeCandidateLimit(NATIVE_CANDIDATE_PAGE_SIZE); }}/></label><label>Readiness<select value={apiFilter} onChange={event => { setApiFilter(event.target.value); setNativeCandidateLimit(NATIVE_CANDIDATE_PAGE_SIZE); }}><option value="all">All APIs</option><option value="review">Conversion review</option><option value="blocked">Needs configuration</option><option value="ready">No detected requirements</option></select></label><button type="button" className="btn btn-secondary" onClick={() => { setNativeCandidateLimit(NATIVE_CANDIDATE_PAGE_SIZE); setNativeCandidateSort({ key: 'sequence', direction: 'asc' }); }}>Sort by Bruno sequence</button><span>{sortedNativeCandidates.length} matching · {selectedNativeCandidates.length} selected across all pages</span></div>
                    <p>Selection covers the entire collection, including filtered-out APIs. Display sorting does not change saved Bruno sequence.</p>
                    {sortedNativeCandidates.length === 0 && <p role="status">No APIs match these filters.</p>}
                    <div ref={nativeTableWrapRef} onScroll={handleNativeTableScroll} className="bruno-native-table-wrap workspace-table-scroll" role="region" aria-label="API selection table; scroll horizontally for details" tabIndex={0}>
                      <table className="bruno-native-table workspace-data-table" data-table-pagination="off">
                        <thead>
                          <tr>
                            <th><span className="sr-only">Selected</span></th>
                            <th aria-sort={nativeCandidateSort.key === 'source' ? (nativeCandidateSort.direction === 'asc' ? 'ascending' : 'descending') : 'none'}>{sortableHeader('Source', 'source')}</th>
                            <th aria-sort={nativeCandidateSort.key === 'script' ? (nativeCandidateSort.direction === 'asc' ? 'ascending' : 'descending') : 'none'}>{sortableHeader('Script name', 'script')}</th>
                            <th aria-sort={nativeCandidateSort.key === 'request' ? (nativeCandidateSort.direction === 'asc' ? 'ascending' : 'descending') : 'none'}>{sortableHeader('Request', 'request')}</th>
                            <th aria-sort={nativeCandidateSort.key === 'status' ? (nativeCandidateSort.direction === 'asc' ? 'ascending' : 'descending') : 'none'}>{sortableHeader('Status', 'status')}</th>
                            <th className="workspace-col-actions" aria-sort={nativeCandidateSort.key === 'details' ? (nativeCandidateSort.direction === 'asc' ? 'ascending' : 'descending') : 'none'}>{sortableHeader('Details', 'details')}</th>
                          </tr>
                        </thead>
                        <tbody>
                          {visibleNativeCandidates.map(candidate => {
                    const selected = selectedCandidateIdSet.has(candidate.candidate_id);
                    const reviewFindings = nativeCandidateReviewFindings(candidate);
                    const diagnosticCount = (candidate.diagnostics || []).length;
                    const missingVariableCount = brunoMissingVariables([candidate], inspection.shared_values, sharedValueSelections, inputBindings).length;
                    const secretCount = (candidate.secret_requirements || []).filter(requirement => selected && credentialDestinationState[requirement.id]?.readyForExecution !== undefined ? !credentialDestinationState[requirement.id].readyForExecution : requirement.destination_value_preserved !== true).length;
                    const status = reviewFindings.length > 0
                        ? 'review'
                        : missingVariableCount > 0
                            ? 'blocked'
                            : secretCount > 0
                                ? 'configure'
                                : diagnosticCount > 0 ? 'warning' : 'ready';
                    const statusLabel = status === 'review'
                        ? 'Review required'
                        : status === 'blocked'
                            ? 'Execution blocked'
                            : status === 'configure'
                                ? 'Configure secrets'
                                : status;
                    const inheritedSources = (candidate.source_mappings || [])
                        .filter(mapping => mapping.role !== 'request')
                        .map(mapping => `${mapping.role || 'source'}: ${mapping.path || ''}`);
                    const inheritedBadges = inheritedSources;
                    return (<tr key={candidate.candidate_id}>
                                <td>
                                  <input type="checkbox" checked={selected} disabled={loading} aria-label={`Select ${candidate.script.name}`} onChange={event => setNativeCandidateSelected(candidate.candidate_id, event.target.checked)}/>
                                </td>
                                <td>
                                  <strong>{candidate.source_path}</strong>
                                  {candidate.sequence !== undefined && <small>Sequence {candidate.sequence}</small>}
                                  {inheritedBadges.length > 0 && (<details><summary>Inherited settings</summary>{inheritedBadges.map(field => <p key={field}>{field}</p>)}</details>)}
                                </td>
                                <td>
                                  {candidate.existing_script && (<div className="bruno-native-existing">
                                      <label>On save
                                        <select value={!selected ? 'skip' : nativeSaveMode(candidate)} disabled={loading} aria-label={`On save for ${candidate.source_path}`} onChange={event => {
                            const choice = event.target.value;
                            if (choice === 'skip') {
                                setNativeCandidateSelected(candidate.candidate_id, false);
                                return;
                            }
                            setNativeSaveModes(previous => ({ ...previous, [candidate.candidate_id]: choice as NativeSaveMode }));
                            if (!selected)
                                setNativeCandidateSelected(candidate.candidate_id, true);
                        }}>
                                          <option value="update">Update existing (new version)</option>
                                          <option value="copy">Create a copy</option>
                                          <option value="skip">Skip</option>
                                        </select>
                                      </label>
                                      <small>Imported before as {candidate.existing_script.name}{candidate.existing_script.ref_key ? ` (${candidate.existing_script.ref_key})` : ''}{candidate.existing_script.matches > 1 ? ` · ${candidate.existing_script.matches} earlier scripts match; ${candidate.existing_script.same_collection ? 'the most recent one from this collection' : 'the most recent one'} is offered` : ''}</small>
                                      {!candidate.existing_script.same_collection && <small>Matched by request path only, so it may belong to another collection.</small>}
                                      {candidate.existing_script.edited_since_import && <small className="bruno-native-existing-warning">Changed in APEX after it was imported. Updating replaces its steps and settings; its name and folder stay.</small>}
                                    </div>)}
                                  <details><summary>Edit script name</summary><input aria-label={`Name for ${candidate.source_path}`} disabled={loading || !selected} value={nativeNameOverrides[candidate.candidate_id] ?? nativeDefaultName(candidate)} onChange={event => setNativeNameOverrides(previous => ({ ...previous, [candidate.candidate_id]: event.target.value }))}/></details>
                                </td>
                                <td><strong>{nativeCandidateMethod(candidate)}</strong><code>{nativeCandidateTarget(candidate)}</code>

                                </td>
                                <td><span className={`bruno-native-status ${status}`}>{statusLabel}</span><small>{countLabel(reviewFindings.length, 'conversion review')} · {countLabel(missingVariableCount, 'missing input')} · {countLabel(secretCount, 'secret binding')}</small></td>
                                <td className="workspace-col-actions">
                                  <button type="button" className="btn btn-ghost bruno-native-review-button" aria-haspopup="dialog" aria-label={selected
                            ? `Review ${candidate.source_path}`
                            : `Preview ${candidate.source_path}; not selected for import`} onClick={() => setNativeReviewCandidateId(candidate.candidate_id)}>
                                    Details
                                  </button>
                                </td>
                              </tr>);
                })}
                        </tbody>
                      </table>
                    </div>
                    {sortedNativeCandidates.length > NATIVE_CANDIDATE_PAGE_SIZE && (<p className="bruno-native-table-pagination" role="status" aria-live="polite">
                        Showing {visibleNativeCandidates.length} of {sortedNativeCandidates.length} matching scripts
                      </p>)}
                  </article>
              </section>

              <ImportReviewTabs
                idPrefix="bruno-inspection"
                active={activeInspectionTab}
                onChange={setActiveInspectionTab}
                counts={{ review: readiness.findingsToResolve, credentials: readiness.secretsNotConfigured, data: readiness.inputsUnresolved }}
                actions={offloadToRail && !committed ? (
                  <div className="script-import-review-actions" role="group" aria-label="Bruno import actions">
                    {onEdit && evidenceCandidate && (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        disabled={loading || runtimeSettingsEditing}
                        onClick={() => onEdit(evidenceScript ?? evidenceCandidate.script)}
                      >
                        Open in Visual Editor
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={!canCommit}
                      aria-describedby={!canCommit && saveBlockers.length > 0 ? 'bruno-save-blockers' : undefined}
                      onClick={() => void commit()}
                    >
                      {commitButtonLabel}
                    </button>
                  </div>
                ) : undefined}
              >

              <section className="bruno-tab-panel" id="bruno-inspection-panel-review" hidden={activeInspectionTab !== 'review'}>
                  <h3 className="sr-only">Conversion acknowledgements</h3>
                  {nativeReviewFindingIds.length > 0 && (<section className="bruno-card bruno-native-acknowledgements">
                      <h4>Review-gated conversions</h4>
                      <p>Each item below is a separate finding in an affected script. To save these incomplete drafts, acknowledge that you understand each limitation. Acknowledgement records awareness only; it does not approve replay or remove the safety gate.</p>
                      {nextNativeFinding && <button type="button" className="btn btn-primary bruno-next-finding" onClick={() => setSelectedNativeFindingId(nextNativeFinding.id)}>Next unresolved finding</button>}
                      <div className="bruno-native-finding-layout">
                        <nav className="bruno-native-finding-queue" aria-label="Import issue queue">
                          {visibleNativeReviewFindings.map((finding, pageIndex) => <div key={finding.id}>
                            {(pageIndex === 0 || visibleNativeReviewFindings[pageIndex - 1].group !== finding.group) && <h5>{nativeReviewGuidance(finding.code, { leftOutHeader: finding.leftOut }).title} <small>{countLabel(nativeFindingCounts.get(finding.group) || 0, 'finding')}</small></h5>}
                            <button type="button" className="bruno-native-finding-row" aria-pressed={selectedNativeFinding?.id === finding.id} onClick={() => setSelectedNativeFindingId(finding.id)} onKeyDown={event => {
                            if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key))
                                return;
                            event.preventDefault();
                            const buttons = Array.from(event.currentTarget.closest('.bruno-native-finding-queue')?.querySelectorAll<HTMLButtonElement>('.bruno-native-finding-row') || []);
                            const nextIndex = event.key === 'Home' ? 0 : event.key === 'End' ? buttons.length - 1 : (pageIndex + (event.key === 'ArrowDown' ? 1 : -1) + buttons.length) % buttons.length;
                            buttons[nextIndex]?.focus();
                        }}><ImportIssueSeverityTag severity="blocker"/><span><strong>{nativeReviewGuidance(finding.code, { leftOutHeader: finding.leftOut }).title}</strong><small>{finding.sourcePath}{selectedHeaderRepairs[finding.id] === 'remove' && finding.leftOut ? ' · left out' : selectedHeaderRepairs[finding.id] ? ' · fixed on save' : acknowledgedFindingIdSet.has(finding.id) ? ' · acknowledged for draft save' : ''}</small></span></button>
                          </div>)}
                        </nav>
                      <div className="bruno-native-acknowledgement-list" aria-label="Selected conversion finding">
                        {visibleNativeReviewFindings.map((finding, pageIndex) => {
                        const index = nativeFindingPageStart + pageIndex;
                        const leftOut = finding.leftOut;
                        const guidance = nativeReviewGuidance(finding.code, { leftOutHeader: leftOut });
                        const detailsId = `bruno-review-finding-${index + 1}`;
                        return (<article key={finding.id} className="bruno-native-acknowledgement-card" hidden={selectedNativeFinding?.id !== finding.id}>
                              <div className="bruno-native-acknowledgement-heading">
                                <strong>{guidance.title}</strong>
                                <span>{finding.sourcePath}</span>
                              </div>
                              <div className="bruno-review-toolbar"><button className="btn btn-secondary" type="button" onClick={() => setNativeSourceCandidateId(nativeCandidates.find(candidate => candidate.source_path === finding.sourcePath)?.candidate_id || '')}>Inspect affected source</button><button className="btn btn-secondary" type="button" onClick={() => { if (finding.code.includes('header') && finding.code !== INVALID_HEADER_FINDING_CODE)
                            goToReviewTab('credentials');
                        else
                            setNativeReviewCandidateId(nativeCandidates.find(candidate => candidate.source_path === finding.sourcePath)?.candidate_id || ''); }}>{finding.code.includes('header') && finding.code !== INVALID_HEADER_FINDING_CODE ? 'Configure header binding' : 'Open API conversion details'}</button></div>
                              <dl id={detailsId}>
                                <div>
                                  <dt>What was found</dt>
                                  <dd>{finding.message}</dd>
                                </div>
                                <div>
                                  <dt>{leftOut ? 'What happens now' : 'Why replay is blocked'}</dt>
                                  <dd>{guidance.impact}</dd>
                                </div>
                                <div>
                                  <dt>{leftOut ? 'Choose before saving' : 'Required before replay'}</dt>
                                  <dd>{guidance.resolution}</dd>
                                </div>
                              </dl>
                              {finding.headerRepair && (<fieldset className="bruno-header-repair">
                                  <legend>Fix on save</legend>
                                  {finding.headerRepair.options.includes('trim') && (<label>
                                      <input type="radio" name={`bruno-header-repair-${finding.id}`} disabled={loading} checked={headerRepairs[finding.id] === 'trim'} onChange={() => setHeaderRepairs(previous => ({ ...previous, [finding.id]: 'trim' }))}/>
                                      {leftOut
                                ? `Put the header back with its first ${finding.headerRepair.kept_characters ?? 0} characters, stopping before ${finding.headerRepair.invalid_character || 'the first character HTTP does not allow'}`
                                : `Keep the first ${finding.headerRepair.kept_characters ?? 0} characters and remove the ${finding.headerRepair.removed_characters ?? 0} from ${finding.headerRepair.invalid_character || 'the first character HTTP does not allow'} onward`}
                                    </label>)}
                                  {finding.headerRepair.options.includes('remove') && (<label>
                                      <input type="radio" name={`bruno-header-repair-${finding.id}`} disabled={loading} checked={headerRepairs[finding.id] === 'remove'} onChange={() => setHeaderRepairs(previous => ({ ...previous, [finding.id]: 'remove' }))}/>
                                      {leftOut ? `Leave the ${finding.headerRepair.header_name || 'invalid'} header out` : `Remove the ${finding.headerRepair.header_name || 'invalid'} header`}
                                    </label>)}
                                  {!leftOut && <label>
                                    <input type="radio" name={`bruno-header-repair-${finding.id}`} disabled={loading} checked={!headerRepairs[finding.id]} onChange={() => setHeaderRepairs(previous => {
                                const next = { ...previous };
                                delete next[finding.id];
                                return next;
                            })}/>
                                    Don’t fix; keep the header as imported
                                  </label>}
                                </fieldset>)}
                              {selectedHeaderRepairs[finding.id]
                            ? <p role="status">{leftOut
                                    ? selectedHeaderRepairs[finding.id] === 'remove' ? 'The header stays out of the script.' : 'The trimmed header is put back when you save.'
                                    : 'This header is fixed when you save, so no acknowledgement is needed.'}</p>
                            : leftOut
                                ? <p role="status">Choose one to continue.</p>
                                : (<label>
                                <input type="checkbox" disabled={loading} checked={acknowledgedFindingIdSet.has(finding.id)} aria-describedby={detailsId} aria-label={`Acknowledge ${guidance.title} for ${finding.sourcePath}`} onChange={event => setAcknowledgedFindingIds(previous => event.target.checked
                                ? [...previous, finding.id]
                                : previous.filter(id => id !== finding.id))}/>
                                I understand this draft remains blocked from replay until this finding is resolved.
                              </label>)}
                            </article>);
                    })}
                      </div>
                      </div>
                      {nativeFindingPageCount > 1 && (<nav className="bruno-native-table-pagination" aria-label="Review-gated conversion pages">
                          <span aria-live="polite">
                            Showing findings {nativeFindingPageStart + 1}–{nativeFindingPageStart + visibleNativeReviewFindings.length} of {nativeReviewFindings.length}. Page {safeNativeFindingPage + 1} of {nativeFindingPageCount}.
                          </span>
                          <div role="group" aria-label="Review finding page controls">
                            <button type="button" className="btn btn-secondary btn-sm" disabled={safeNativeFindingPage === 0} onClick={() => setNativeFindingPage(Math.max(0, safeNativeFindingPage - 1))}>
                              Previous {NATIVE_FINDING_PAGE_SIZE}
                            </button>
                            <button type="button" className="btn btn-secondary btn-sm" disabled={safeNativeFindingPage >= nativeFindingPageCount - 1} onClick={() => setNativeFindingPage(Math.min(nativeFindingPageCount - 1, safeNativeFindingPage + 1))}>
                              Next {NATIVE_FINDING_PAGE_SIZE}
                            </button>
                          </div>
                        </nav>)}
                    </section>)}

                  <section className="bruno-summary-grid">
                    <article className="bruno-card">
                      <h3>Collection</h3>
                      <strong>{inspection.result.collection.name}</strong>
                      <p>{countLabel(inspection.result.fidelity.executable_items, 'request')} detected{inspection.result.fidelity.preserved_apps > 0 ? ` · ${countLabel(inspection.result.fidelity.preserved_apps, 'Bruno App')} preserved` : ''}</p>
                      {errorIntent.requests > 0 && (<p className="bruno-intent" role="note">
                          {errorIntent.requests} of {countLabel(nativeCandidates.length, 'request')} {errorIntent.requests === 1 ? 'expects' : 'expect'} an error response (HTTP {errorIntent.statuses.join(', ')}). A run passes when the target answers with that error.
                        </p>)}
                      <CollectionTree items={inspection.result.collection.items}/>
                      <SkippedFilesList files={skippedFiles} total={skippedFileTotal}/>
                    </article>
                    <article className="bruno-card">
                      <h3>Fidelity and capabilities</h3>
                      <dl className="bruno-details">
                        <div><dt>Selected native conversion</dt><dd>{replayBlockingFindingCount ? "Review required" : "No conversion review gates"}</dd></div><div><dt>Source bundle preservation</dt><dd>{inspection.result.fidelity.status}</dd></div>
                        <div><dt>Compatibility</dt><dd>{inspection.result.fidelity.compatibility}</dd></div>
                        <div><dt>Bundle</dt><dd>{formatBytes(inspection.result.manifest.total_bytes)}</dd></div>
                        <div><dt>Requests</dt><dd>{inspection.result.capabilities.request_types.join(', ') || 'None'}</dd></div>
                        {hookTotal > 0 && <div><dt>Scripts and tests</dt><dd>{countLabel(convertedHooks, 'JavaScript hook')} converted to native steps and checks{unconvertedHooks > 0 ? ` · ${unconvertedHooks} not converted` : ''}</dd></div>}
                        {conversionLimits.length > 0 && <div><dt>Conversion limits</dt><dd>{conversionLimits.join(', ')} {conversionLimits.length === 1 ? 'needs' : 'need'} translation before replay</dd></div>}
                      </dl>
                    </article>
                  </section>
                  {!offloadToRail && (
                  <section className="bruno-card bruno-validation-guidance" aria-labelledby="bruno-validation-guidance-title">
                    <div className="bruno-card-heading">
                      <div>
                        <h3 id="bruno-validation-guidance-title">Recommended configuration</h3>
                        <p>Based on the validated source, complete these choices in order.</p>
                      </div>
                    </div>
                    <ol>
                      <li className={selectedNativeCandidates.length > 0 ? 'ready' : 'warning'}>
                        <strong>Script selection</strong>
                        <span>{nativeCandidates.length === 1 ? 'Keep the API selected to import it.' : `Keep all ${nativeCandidates.length} APIs selected unless you intentionally want a partial import.`}</span>
                      </li>
                      <li className={selectedNativeCandidates.length > 0 && (destinationFolderId || autoCreateFolderName || !nativeCreatesScripts) ? 'ready' : 'warning'}>
                        <strong>Destination</strong>
                        <span>{readiness.destination === 'Choose a script folder'
                    ? 'Create or select a script folder; native batches cannot be saved to the project root.'
                    : `${readiness.destination}.`}</span>
                      </li>
                      <li className={!readiness.credentialsPending && readiness.secretsNotConfigured === 0 ? 'ready' : 'warning'}>
                        <strong>Credentials</strong>
                        <span>{requirements.length === 0
                    ? 'No credential bindings are required.'
                    : readiness.credentialsPending
                        ? `Review ${countLabel(requirements.length, 'detected credential requirement')}. Keep preserved source values for exact replay, or explicitly bind them to project secrets.`
                        : readiness.secretsNotConfigured > 0
                            ? committed
                                ? `${countLabel(readiness.secretsNotConfigured, 'project secret')} must still be configured before execution.`
                                : `Destination choices are valid; ${countLabel(readiness.secretsNotConfigured, 'project secret')} must still be configured before execution. Saving now is allowed.`
                            : `Credential handling is complete for ${countLabel(requirements.length, 'detected requirement')}.`}</span>
                      </li>
                      <li className={readiness.inputsUnresolved === 0 ? 'ready' : 'warning'}>
                        <strong>Runtime variables</strong>
                        <span>{readiness.inputsUnresolved > 0
                    ? `Configure ${countLabel(readiness.inputsUnresolved, 'unresolved variable')} before execution. Saving is allowed, but replay remains blocked.`
                    : readiness.inputsEntered > 0
                        ? `All referenced variables have values; ${countLabel(readiness.inputsEntered, 'value')} entered in this review.`
                        : 'All referenced variables resolve from the imported source.'}</span>
                      </li>
                      <li className={readiness.findingsToResolve === 0 ? 'ready' : 'warning'}>
                        <strong>Review findings</strong>
                        <span>{readiness.findingsToResolve === 0
                    ? 'No outstanding review finding.'
                    : `Resolve ${countLabel(readiness.findingsToResolve, 'finding')} before saving: choose a fix or acknowledge each one.`}</span>
                      </li>
                    </ol>
                  </section>
                  )}

                  <details className="bruno-card"><summary>Automatically handled source protection</summary>
                    <p>These events describe source sanitization. Credential values still needed before replay are listed in Credentials.</p>
                    <div className="bruno-findings">{(inspection.result.security_findings || []).filter(finding => !finding.code.includes('review_required')).map(finding => <div className="bruno-finding" key={`${finding.code}-${finding.path || ''}`}><span>{finding.summary}</span><details><summary>Technical detail</summary><code>{finding.code}</code>{finding.path && <p>{finding.path}</p>}</details></div>)}</div>
                  </details>

                  {!committed && (<section className="bruno-commit-bar">
                      <div>
                        <p role="status">Before replay: {countLabel(readiness.secretsNotConfigured, 'secret')} not configured · {countLabel(readiness.inputsUnresolved, 'input')} unresolved · {countLabel(replayBlockingFindingCount, 'conversion repair')}.</p><p>Saving keeps this review open. Then create a scenario from the saved scripts, or debug one iteration of a script against a controlled target; open a script in the Visual Editor to resolve remaining conversion requirements. Import More Files starts a new review.</p><strong>{`Save ${selectedNativeCandidates.length} native script${selectedNativeCandidates.length === 1 ? '' : 's'}`}</strong>
                        <span>{!nativeCreatesScripts && selectedNativeUpdates.length > 0
                        ? `Saving updates ${selectedNativeUpdates.length} existing script${selectedNativeUpdates.length === 1 ? '' : 's'} in place as a new version, atomically. No folder is used.`
                        : destinationFolderId
                            ? `New scripts will be saved atomically to the selected folder${updatePlacementNote}.`
                            : autoCreateFolderName
                                ? `Saving creates the script folder “${autoCreateFolderName}” and saves new scripts to it atomically${updatePlacementNote}.`
                                : 'Select a destination folder before saving.'}</span>
                        {saveBlockers.length > 0 && (<div id="bruno-save-blockers" className="bruno-save-blockers" role="status">
                            <strong>Save is unavailable for these reasons:</strong>
                            <ul>{saveBlockers.map(blocker => <li key={blocker}>{blocker}</li>)}</ul>
                            {readiness.secretsNotConfigured > 0 && <p>{readiness.secretsNotConfigured} project secret{readiness.secretsNotConfigured === 1 ? ' is' : 's are'} still unconfigured, but that does not prevent saving.</p>}
                            {readiness.inputsUnresolved > 0 && <p>{readiness.inputsUnresolved} unresolved runtime variable{readiness.inputsUnresolved === 1 ? ' does' : 's do'} not prevent saving, but must be configured before execution.</p>}
                          </div>)}
                        {error && (<div className="settings-error" role="alert">
                            Save failed: {error}
                          </div>)}
                      </div>
                      {!offloadToRail && (
                        <button className="btn btn-primary" disabled={!canCommit} aria-describedby={!canCommit && saveBlockers.length > 0 ? 'bruno-save-blockers' : undefined} onClick={() => void commit()}>
                          {commitButtonLabel}
                        </button>
                      )}
                    </section>)}
              </section>
              <section className="bruno-tab-panel" id="bruno-inspection-panel-credentials" hidden={activeInspectionTab !== 'credentials'}>
                  {!committed && (<>
                      <h3>Credentials</h3>
                      <p>Configure missing values now, or configure later — replay stays blocked until the selected bindings have usable values.</p>
                      {projectId && <button className="btn btn-secondary" type="button" onClick={() => setSecretsOpen(true)}>Open Secrets</button>}
                      <SecretBindingReview inlineEditing={offloadToRail} ref={credentialReviewRef} requirements={credentialRequirements} reviewGeneration={credentialReviewIdentity} disabled={loading || creatingFolder || protectedSessionExpired} projectId={projectId} sourceSecretSessionExpiresAt={inspection?.expires_at} sourceMigrationAllowed={sourceMigrationAvailable} externalSourceMigrationSelected={migrateSecrets} onExternalSourceMigrationChange={setMigrateSecrets} onApply={applyCredentialBindings} onPreparedChange={setPreparedSecrets} onRequirementDestinationStateChange={setCredentialDestinationState} onProjectSecretsConfigured={handleProjectSecretsConfigured}/>
                      {projectSecretsConfiguredForReview && (<div className="bruno-preflight" role="status">
                          Project-secret values configured during this review remain in Project Secrets independently of script saving.
                          {' '}If script saving fails, retrying this save reuses those configured values. Any atomic-save promise on this page applies to scripts, not external secret-store writes.
                        </div>)}
                    </>)}
                  {committed && (readiness.secretsUnknown || readiness.secretsNotConfigured > 0) && (<section className="bruno-card bruno-unset-secrets">
                      <h3>Project secrets still without a value</h3>
                      {secretsStillUnset
                        ? <><p>Replay stays blocked until each of these has a value.</p><ul>{secretsStillUnset.map(name => <li key={name}><code>{name}</code></li>)}</ul></>
                        : <p>The saved scripts’ project secrets could not be checked. Open Secrets to confirm each one has a value before a run.</p>}
                      {projectId && <button className="btn btn-secondary" type="button" onClick={() => { setSharedAssetsSection('secrets'); setSecretsOpen(true); }}>Open Secrets</button>}
                    </section>)}
                  {committed && !readiness.secretsUnknown && readiness.secretsNotConfigured === 0 && (
                    <p className="import-review-empty">All credential bindings for the saved batch are configured. Use Open Secrets to manage secret values.</p>
                  )}
                  {secretsOpen && projectId && <SharedAssetsDialog projectId={projectId} section={sharedAssetsSection} onClose={() => {
                    setSecretsOpen(false)
                    // Back in the review: the secrets as they are now.
                    if (committed)
                        refreshSecretsStillUnset()
                    else {
                        credentialReviewRef.current?.refreshStatuses()
                        setProjectSecretsReloadSeq(previous => previous + 1)
                    }
                  }} />}
                  {keptHeaders.length > 0 && (<details className="bruno-card bruno-kept-headers">
                      <summary>Kept as imported: {countLabel(keptHeaders.length, 'header')}</summary>
                      <p>Cookies and session, anti-forgery and trace headers carry values the source recorded, not credentials, so credential review leaves them as imported. A value the export redacted is asked for under Data &amp; parameters, and one HTTP cannot send is a review finding.</p>
                      <ul>{keptHeaders.map(header => <li key={header.name}><code>{header.name}</code> <span>{countLabel(header.requests, 'request')}</span></li>)}</ul>
                    </details>)}
              </section>

              <section className="bruno-tab-panel" id="bruno-inspection-panel-data" hidden={activeInspectionTab !== 'data'}>
                  {!committed && <BrunoDataReview key={inspection.import_session_id} candidates={selectedNativeCandidates} shared={inspection.shared_values} values={sharedValueSelections} onChange={setSharedValueSelections} bindings={inputBindings} onBindingsChange={handleInputBindingsChange} previous={inspection.previous_inputs} loadDataPools={loadDataPools} projectSecrets={projectSecrets} environments={inspection.result.environments} onInspect={setNativeSourceCandidateId} onCredentials={() => goToReviewTab('credentials')} onOpenSharedAssets={projectId ? section => { setSharedAssetsSection(section); setSecretsOpen(true); } : undefined} disabled={loading || protectedSessionExpired}/>}
                  {!committed && <BrunoGeneratedValues groups={generatedValueGroups} choices={generatedValueChoices} onChange={setGeneratedValueChoices} disabled={loading || protectedSessionExpired}/>}
                  {committed && (
                    <p className="import-review-empty">Variables and data bindings were applied when the batch was saved. Open a saved script in Author to adjust parameters or data pools.</p>
                  )}
              </section>
              {(['runtime', 'dsl', 'source'] as const).map(section => <section key={section} className="bruno-tab-panel" id={`bruno-inspection-panel-${section}`} hidden={activeInspectionTab !== section}>
                {/* The runtime panel stays mounted, hidden, while it holds an unapplied edit, so leaving the tab keeps the edit. */}
                {(activeInspectionTab === section || (section === 'runtime' && runtimeSettingsEditing)) && (evidenceCandidate
                    ? <>
                      {/* The runtime editor is keyed by the API, so changing it while an edit is held would drop the edit. */}
                      <div className="bruno-review-toolbar">
                        <label className="bruno-evidence-picker">API<select value={evidenceCandidate.candidate_id} disabled={runtimeSettingsEditing} aria-describedby={runtimeSettingsEditing ? `bruno-evidence-picker-held-${section}` : undefined} onChange={event => setEvidenceCandidateId(event.target.value)}>{nativeCandidates.map(candidate => <option key={candidate.candidate_id} value={candidate.candidate_id}>{candidate.source_path}</option>)}</select></label>
                        {!offloadToRail && onEdit && !committed && (section === 'runtime' || section === 'dsl') && (
                          <button type="button" className="btn btn-secondary btn-sm" disabled={loading || runtimeSettingsEditing} onClick={() => onEdit(evidenceScript ?? evidenceCandidate.script)}>
                            Open in Visual Editor
                          </button>
                        )}
                      </div>
                      {runtimeSettingsEditing && <p className="form-hint" id={`bruno-evidence-picker-held-${section}`}>Apply or cancel the runtime settings edit before choosing another API.</p>}
                      {section === 'runtime'
                        ? <>
                          {offloadToRail && !committed ? (
                            <details className="bruno-card bruno-runtime-summary-details">
                              <summary>Inherited Bruno request summary ({evidenceCandidate.source_path})</summary>
                              <BrunoRuntimeSettings candidate={{ ...evidenceCandidate, script: evidenceScript ?? evidenceCandidate.script }} scriptName={nativeScriptName(evidenceCandidate) || evidenceCandidate.script.name} limits={conversionLimits} onReview={() => goToReviewTab('review')}/>
                            </details>
                          ) : (
                            <BrunoRuntimeSettings candidate={{ ...evidenceCandidate, script: evidenceScript ?? evidenceCandidate.script }} scriptName={nativeScriptName(evidenceCandidate) || evidenceCandidate.script.name} limits={conversionLimits} onReview={() => goToReviewTab('review')}/>
                          )}
                          {!committed && <ImportSettingsProvider key={`${inspection.import_session_id}:${evidenceCandidate.candidate_id}`} script={evidenceScript ?? evidenceCandidate.script} identity={evidenceCandidate.candidate_id} disabled={loading || protectedSessionExpired} onBusyChange={setRuntimeSettingsEditing} onChangesApplied={changes => recordRuntimeEdit(inspection.import_session_id || '', evidenceCandidate.candidate_id, changes)} onApplied={result => recordRuntimeEdit(inspection.import_session_id || '', evidenceCandidate.candidate_id, [], result.script)}>
                            <ImportRuntimeSettingsTable script={evidenceScript ?? evidenceCandidate.script} scriptLabel={nativeScriptName(evidenceCandidate) || evidenceCandidate.script.name}/>
                          </ImportSettingsProvider>}
                        </>
                        : section === 'dsl'
                            ? <BrunoDSLPreview script={evidenceScript ?? evidenceCandidate.script}/>
                            : <BrunoSourceMappings candidate={evidenceCandidate} onInspect={() => setNativeSourceCandidateId(evidenceCandidate.candidate_id)}/>}
                    </>
                    : <p>No API evidence was generated.</p>)}
              </section>)}
              </ImportReviewTabs>
            </>)}

          {nativeReviewCandidate && (<BrunoNativeReviewDialog candidate={{ ...nativeReviewCandidate, missing_variables: brunoMissingVariables([nativeReviewCandidate], inspection.shared_values, selectedCandidateIdSet.has(nativeReviewCandidate.candidate_id) ? sharedValueSelections : {}, selectedCandidateIdSet.has(nativeReviewCandidate.candidate_id) ? inputBindings : {}) }} candidateSelected={selectedCandidateIdSet.has(nativeReviewCandidate.candidate_id)} requirementDestinationState={credentialDestinationState} onSource={() => { setNativeReviewCandidateId(null); setNativeSourceCandidateId(nativeReviewCandidate.candidate_id); }} onRepair={tab => { setNativeReviewCandidateId(null); goToReviewTab(tab); }} onEdit={onEdit && !committed ? () => onEdit(reviewedRuntime[nativeReviewCandidate.candidate_id]?.script ?? nativeReviewCandidate.script) : undefined} onClose={() => setNativeReviewCandidateId(null)}/>)}
          {nativeSourceCandidate && (<BrunoNativeSourceDialog candidate={nativeSourceCandidate} importSessionId={inspection.import_session_id || ''} projectId={projectId || ''} loadSource={api.getBrunoImportSessionSource} onClose={() => setNativeSourceCandidateId(null)}/>)}
        </>)}

      {!offloadToRail && saveConfirmationNode}



      {committed && !offloadToRail && isNativeCommitResponse(committed) && (<section className="bruno-card bruno-committed">
          <div className="bruno-card-heading">
            <div>
              <span className="bruno-kicker">Native batch saved</span>
              <h3>{committed.count ?? committed.scripts?.length ?? 0} API script{(committed.count ?? committed.scripts?.length ?? 0) === 1 ? '' : 's'} created</h3>
              <p>{committed.idempotent_replay ? 'The existing idempotent batch receipt was returned.' : 'The complete selected batch was committed atomically.'}</p>
            </div>
          </div>
          <div className="bruno-native-saved-list">
            {(committed.scripts || []).map(script => (<span key={script.id || script.name}><strong>{script.name}</strong><small>{script.ref_key || script.id}</small></span>))}
          </div>
        </section>)}
    </div>);
}
export function BrunoImportPreviewScript({ script }: {
    script: ScriptDefinition;
}) {
    return (<SourceCodeViewer ariaLabel="APEX Load DSL script JSON" className="bruno-native-review-code-viewer" semanticMode="apex-dsl" sourcePath="apex-load-script.json" value={JSON.stringify(script, null, 2)}/>);
}
