import { useRef, useState } from 'react'
import type { ScriptDataSource, ScriptDefinition } from '../types/scripts'
import { assetUploadKey, fileAssetSources, isFileAssetReady, mergeUploadedFileAsset } from './importFileAssetUtils'

export interface ImportFileAssetsProps {
  script: ScriptDefinition
  disabled?: boolean
  /** Uploads one file for a source and resolves to the stored data source the server returned. */
  upload: (source: ScriptDataSource, file: File) => Promise<ScriptDataSource>
  /** Called with the script whose data source now points at the uploaded asset. */
  onUploaded: (script: ScriptDefinition) => void
}

export default function ImportFileAssets({
  script,
  disabled = false,
  upload,
  onUploaded,
}: ImportFileAssetsProps) {
  const [uploads, setUploads] = useState<Record<string, { pending: boolean; fileName?: string; error?: string }>>({})
  const latestScriptRef = useRef(script)
  latestScriptRef.current = script
  const uploadingCountRef = useRef(0)
  const assets = fileAssetSources(script)
  if (assets.length === 0) return null

  const readyCount = assets.filter(isFileAssetReady).length
  const hasMissing = readyCount < assets.length
  const isAnyUploading = Object.values(uploads).some(entry => entry.pending)

  const handleFileSelected = async (source: ScriptDataSource, index: number, file: File) => {
    if (disabled || isAnyUploading || uploadingCountRef.current > 0) return
    const key = assetUploadKey(source, index)
    uploadingCountRef.current += 1
    setUploads(prev => ({
      ...prev,
      [key]: { pending: true, fileName: file.name },
    }))
    try {
      const stored = await upload(source, file)
      setUploads(prev => ({
        ...prev,
        [key]: { pending: false, fileName: file.name },
      }))
      const currentScript = latestScriptRef.current
      const currentSources = currentScript.data_sources || []
      const resolvedIndex = currentSources[index]?.name === source.name
        ? index
        : currentSources.findIndex(entry => entry.name === source.name)
      if (resolvedIndex < 0) return
      const nextScript = mergeUploadedFileAsset(currentScript, resolvedIndex, stored)
      latestScriptRef.current = nextScript
      onUploaded(nextScript)
    } catch (error: unknown) {
      setUploads(prev => ({
        ...prev,
        [key]: {
          pending: false,
          fileName: file.name,
          error: error instanceof Error ? error.message : 'Asset upload failed',
        },
      }))
    } finally {
      uploadingCountRef.current = Math.max(0, uploadingCountRef.current - 1)
    }
  }

  return (
    <div className="sample-import-assets">
      <div className="sample-import-assets-header">
        <div>
          <h4>Import assets</h4>
          <p>{hasMissing ? 'Upload the files these steps send. A step that sends a missing file stays blocked until its file is uploaded and the script is saved.' : 'All imported file assets are ready for replay.'}</p>
        </div>
        <span>{readyCount}/{assets.length} ready</span>
      </div>
      <div className="sample-import-assets-list">
        {assets.map(source => {
          const ready = isFileAssetReady(source)
          const fullIndex = (script.data_sources || []).indexOf(source)
          const key = assetUploadKey(source, fullIndex)
          const uploadState = uploads[key]
          return (
            <div key={key} className={`sample-import-asset-row ${ready ? 'ready' : 'missing'}`}>
              <div className="sample-import-asset-main">
                <strong>{source.file_name || source.name}</strong>
                <small>{source.content_type || 'application/octet-stream'} · {source.name}</small>
                {ready && <small>{source.storage_ref || source.path || 'Inline asset data'}</small>}
                {uploadState?.error && <small className="sample-import-asset-error">{uploadState.error}</small>}
                {uploadState?.fileName && !uploadState.error && <small>Uploaded {uploadState.fileName}</small>}
              </div>
              <div className="sample-import-asset-controls">
                <span className={`sample-import-asset-status ${ready ? 'ready' : 'missing'}`}>{ready ? 'Ready' : 'Missing asset'}</span>
                {!ready && (
                  <label className="btn btn-secondary btn-sm">
                    {uploadState?.pending ? 'Uploading…' : 'Upload asset'}
                    <input
                      type="file"
                      aria-label={`Upload asset for ${source.name}`}
                      disabled={uploadState?.pending || isAnyUploading || disabled}
                      hidden
                      onChange={event => {
                        const file = event.target.files?.[0]
                        event.target.value = ''
                        if (file) void handleFileSelected(source, fullIndex, file)
                      }}
                    />
                  </label>
                )}
              </div>
            </div>
          )
        })}
      </div>
    </div>
  )
}
