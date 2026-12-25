import { useEffect, useRef, useState, type MutableRefObject } from 'react'

import { useScriptApi } from '../hooks/api/useScriptApi'
import type { AppiumAppConfig, AppiumAppFile, ScriptDefinition } from '../types/scripts'
import { appiumAppFileProblem, appiumAppWith } from './appiumRuntimeModel'

export interface AppiumAppUpload {
  /** The name of the file under way, or nothing. */
  uploading: string
  error: string
  upload: (file: File) => Promise<void>
}

interface UploadEditor {
  /** Changes when the editor opens another script, not when it saves this one. */
  scope: number
  scriptId?: string | null
  projectId?: string
  /** The script as it is now, not as it was rendered. */
  readScript: () => ScriptDefinition
  /** Why the script cannot be edited now, or nothing. */
  blockedBy: () => string
  onEdit: (edit: (script: ScriptDefinition) => ScriptDefinition) => void
  /** Told of every upload that ended without its file in the script. */
  onError: (message: string) => void
}

interface RunningUpload {
  name: string
  /** The script's app when the upload began. */
  before?: AppiumAppConfig
  /** The editor that has the script; none between the save of a new script and the editor that opens it. */
  owner: { editor: MutableRefObject<UploadEditor>; scope: number; show: (uploading: string, error: string) => void } | null
  outcome?: { file: AppiumAppFile } | { failure: string }
  /** The saved script it was left to, see handedOver. */
  savedId?: string
}

/**
 * Uploads of scripts saved for the first time, by script id. The page replaces
 * the editor of a new script with one of the saved script, which takes its
 * upload from here.
 */
const handedOver = new Map<string, RunningUpload>()

/** Gives an upload that has ended to the script of the editor that has it. */
function settle(run: RunningUpload) {
  const { owner, outcome, name, before } = run
  if (!owner || !outcome) return
  run.owner = null
  const editor = owner.editor.current
  let error = ''
  if ('failure' in outcome) {
    error = editor.scope === owner.scope ? outcome.failure : `${name} was not uploaded: ${outcome.failure}`
  } else if (editor.scope !== owner.scope) {
    error = `${name} was uploaded after its script was closed, so that script does not have it. Open the script and choose the file again.`
  } else if (editor.readScript().protocol !== 'appium') {
    error = `${name} was not added: the script is no longer a device script.`
  } else if (editor.blockedBy()) {
    error = `${name} was uploaded but not added to the script. ${editor.blockedBy()}`
  } else {
    // Only the app changes, in the script as it is now.
    editor.onEdit(script => {
      const app = script.config.appium?.app
      const otherApp = (app?.ref && app.ref !== before?.ref) || (app?.file && app.file.sha256 !== before?.file?.sha256)
      // Removing the file cleared them: any there now were typed since.
      const old = before?.file && !app?.file ? undefined : before
      return { ...script, config: { ...script.config, appium: { ...script.config.appium, app: appiumAppWith(app, {
        file: outcome.file,
        // Typed during the upload, they are the new file's, unless another
        // app was named for them.
        ...(!otherApp && app?.version !== old?.version && { version: app?.version }),
        ...(!otherApp && app?.build !== old?.build && { build: app?.build }),
      }) } } }
    })
  }
  if (error) editor.onError(error)
  owner.show('', error)
}

/**
 * The upload of a script's app file. The script editor holds it, not the
 * settings view: a large app uploads while other tabs are open and edited,
 * and the view is not rendered then.
 */
export function useAppiumAppUpload(props: UploadEditor): AppiumAppUpload & {
  /** Leaves the upload to the editor that opens this saved script. */
  handOver: (scriptId: string) => void
} {
  const { scope, scriptId, projectId, readScript } = props
  const { uploadDeviceApp } = useScriptApi()
  const [state, setState] = useState({ scope, uploading: '', error: '' })
  const editor = useRef(props)
  editor.current = props
  const running = useRef<RunningUpload | null>(null)

  const own = (run: RunningUpload, ownScope: number) => {
    running.current = run
    run.owner = { editor, scope: ownScope, show: (uploading, error) => {
      if (running.current === run) setState({ scope: ownScope, uploading, error })
    } }
  }
  const ownRef = useRef(own)
  ownRef.current = own
  useEffect(() => {
    const run = scriptId && handedOver.get(scriptId)
    if (!run) return
    handedOver.delete(scriptId)
    ownRef.current(run, scope)
    setState({ scope, uploading: run.name, error: '' })
    // The effects of this render still load the script into the editor.
    queueMicrotask(() => settle(run))
  }, [scope, scriptId])
  useEffect(() => () => {
    const run = running.current
    // The saved script's editor mounts in the commit that ends this one. None
    // did when the user left with the save: the script does not get the file,
    // also when it is opened later.
    setTimeout(() => {
      if (run?.savedId && handedOver.get(run.savedId) === run) handedOver.delete(run.savedId)
    }, 0)
  }, [scope])

  const upload = async (file: File) => {
    const problem = appiumAppFileProblem(file) || (projectId ? '' : 'Save the script in a project first.')
    if (problem) {
      running.current = null
      setState({ scope, uploading: '', error: problem })
      return
    }
    const run: RunningUpload = { name: file.name, before: readScript().config.appium?.app, owner: null }
    own(run, scope)
    setState({ scope, uploading: file.name, error: '' })
    try {
      const { file_name, storage_ref, sha256, size_bytes } = await uploadDeviceApp(file, { project_id: projectId! })
      run.outcome = { file: { file_name, storage_ref, sha256, size_bytes } }
    } catch (failure) {
      run.outcome = { failure: failure instanceof Error ? failure.message : 'The app could not be uploaded.' }
    }
    settle(run)
  }
  const handOver = (savedId: string) => {
    const run = running.current
    if (!run?.owner || run.owner.scope !== scope) return
    run.owner = null
    run.savedId = savedId
    handedOver.set(savedId, run)
  }
  const mine = state.scope === scope
  return { uploading: mine ? state.uploading : '', error: mine ? state.error : '', upload, handOver }
}
