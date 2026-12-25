import type { AppiumAppConfig, AppiumConfig } from '../types/scripts'
import { appiumTargetsIOS } from './appiumIPadModel'
import { appiumAppWith } from './appiumRuntimeModel'
import type { AppiumAppUpload } from './useAppiumAppUpload'

/**
 * The app build under test: a reference, or on a device cloud an uploaded
 * file, with the identity the run report shows.
 */
export default function AppiumAppFields({ config, cloudLabel, appUpload, onChange }: {
  config: AppiumConfig
  /** The device cloud's name; absent when the provider takes no uploads. */
  cloudLabel?: string
  /** Absent where the settings are only shown. */
  appUpload?: AppiumAppUpload
  onChange: (config: AppiumConfig) => void
}) {
  const app = config.app || {}
  const { uploading = '', error = '' } = appUpload || {}
  const set = (change: Partial<AppiumAppConfig>) => onChange({ ...config, app: appiumAppWith(config.app, change) })

  return (
    <>
      <label className="full-width" data-catalog-path="config.appium.app.ref">
        <span>App reference</span>
        <input
          autoComplete="off"
          spellCheck={false}
          value={app.ref || ''}
          disabled={!!app.file || !!uploading}
          onChange={e => set({ ref: e.target.value })}
          placeholder={cloudLabel ? 'bs://… or kobiton-store:…' : 'A path or URL the Appium server can read'}
        />
        <span className="field-hint">
          {app.file ? 'The app file is used. Remove it to name a reference.' : 'Used when the capabilities name no app.'}
        </span>
      </label>
      {(cloudLabel || app.file) && (
        <div className="full-width" data-catalog-path="config.appium.app.file.file_name">
          <span>App file</span>
          {app.file && (
            <div>
              <code>{app.file.file_name || 'Uploaded app'}</code>{' '}
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => set({ file: undefined })}>Remove file</button>
            </div>
          )}
          {cloudLabel && appUpload && (
            <label className="btn btn-secondary file-btn">
              {uploading ? `Uploading ${uploading}…` : app.file ? 'Replace app file' : 'Choose app file'}
              <input
                type="file"
                accept=".apk,.ipa"
                disabled={!!uploading}
                onChange={e => {
                  const file = e.target.files?.[0]
                  e.target.value = ''
                  if (file) void appUpload.upload(file)
                }}
              />
            </label>
          )}
          {error
            ? <span className="field-error" role="alert">{error}</span>
            : <span className="field-hint">
                {uploading
                  ? 'You can go on editing. Keep the script open until the upload ends.'
                  : cloudLabel
                  ? `An .apk or .ipa of up to 256 MB. APEX sends it to ${cloudLabel} before each run and nowhere else.`
                  : 'This device provider takes no app files. Remove the file and name a reference.'}
              </span>}
        </div>
      )}
      <label data-catalog-path="config.appium.app.id">
        <span>App ID</span>
        <input autoComplete="off" spellCheck={false} value={app.id || ''} onChange={e => set({ id: e.target.value })} placeholder="com.example.shop" />
        <span className="field-hint">Bundle ID or package name, for app launches and crash detection.{appiumTargetsIOS(config) && ' It does not open the app: App bundle ID in iPad setup does.'}</span>
      </label>
      <label data-catalog-path="config.appium.app.version">
        <span>App version</span>
        <input autoComplete="off" value={app.version || ''} onChange={e => set({ version: e.target.value })} placeholder="4.2.0" />
        <span className="field-hint">Reported when neither the provider nor the device says which version ran.</span>
      </label>
      <label data-catalog-path="config.appium.app.build">
        <span>App build</span>
        <input autoComplete="off" value={app.build || ''} onChange={e => set({ build: e.target.value })} placeholder="120" />
      </label>
    </>
  )
}
