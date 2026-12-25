import { useId, type ReactNode } from 'react'

import type { AppiumConfig } from '../types/scripts'
import {
  ipadAppDataWarning, ipadBundleID, ipadUDID, capabilitySwitchedOn, withIPadBundleID, withIPadKeepSignedIn, withIPadUDID,
} from './appiumIPadModel'
import { appiumDeviceCloud, appiumEvidenceWith } from './appiumRuntimeModel'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { secretReferenceNames } from './protocolRuntimeOptions'

/** Where the guide says how to set up a held iPad; a new tab keeps the script being edited. */
const HELD_IPADS_HELP = '#/docs?guide=user-guide&article=scenarios&section=held-ipads'

/** What a video shows and, outside a device cloud, what a real iPad needs for one. */
export function AppiumVideoNote({ id, cloud }: { id: string; cloud: boolean }) {
  return (
    <span id={id} className="field-hint">
      The video shows everything on the screen, the sign-in and notifications too, so use synthetic data and a test account.
      {!cloud && <>
        {' '}A real iPad on your own Appium server needs iPadOS 18 or newer and a root tunnel on its Mac. Recording may slow the iPad.{' '}
        <a href={preserveWorkspaceScopeHref(HELD_IPADS_HELP, window.location.hash)} target="_blank" rel="noreferrer">Set up video: Held iPads in Help</a>
      </>}
    </span>
  )
}

/**
 * What an iPad script needs, first and in one place. Every field reads and
 * writes config.appium itself (capabilities and evidence), so it agrees with
 * the raw capabilities under Advanced.
 */
export default function AppiumIPadSetup({ config, connection, localChosen, onChange }: {
  config: AppiumConfig
  /** The Appium server URL and device provider fields. */
  connection: ReactNode
  /** The setup picked the Local provider for the author. */
  localChosen: boolean
  onChange: (config: AppiumConfig) => void
}) {
  const id = useId()
  const provider = (config.provider?.name || '').trim().toLowerCase()
  const cloud = appiumDeviceCloud(provider)
  const udid = ipadUDID(config)
  const listed = (config.devices?.length ?? 0) > 0
  const udidReferences = secretReferenceNames(udid)
  const udidOff = !udid && (listed
    ? 'This script has a device list, so each device has its own UDID: see Devices under Advanced.'
    : provider === 'browserstack'
      ? 'BrowserStack chooses a device by its name, not by UDID: name it under Advanced, in Devices or Device cloud options.'
      : '')
  const udidHint = cloud
    ? `${cloud.label} chooses the device. Leave this blank unless its documentation asks for a UDID.`
    : 'Save the UDID as a project secret and write it here as {{secret.IPAD_UDID}}. To find it, connect the iPad and open Window > Devices and Simulators in Xcode: it is the Identifier.'
  const udidProblem = listed && udid
    ? 'Remove this UDID: the device list names each device.'
    : udid.trim().toLowerCase() === 'auto'
      ? "auto can open a simulator: enter the iPad's UDID."
      : !udid && !udidOff && provider === 'local'
        ? "Enter the iPad's UDID. The Local provider needs it, or Appium would open a simulator."
        : ''
  const warning = ipadAppDataWarning(config)
  const video = config.evidence?.video === true

  return (
    <div className="appium-ipad-setup" role="group" aria-labelledby={`${id}-title`}>
      <h5 id={`${id}-title`}>iPad setup</h5>
      <div className="form-grid">
        {connection}
        <span className="full-width field-hint" role="status">
          {localChosen && provider === 'local' && 'Device provider set to Local, because the script names the iPad by its UDID. Change it above if something else chooses the device.'}
        </span>
        <div className="runtime-field-with-tip" data-override-path="config.appium.capabilities">
          <label htmlFor={`${id}-udid`}>iPad UDID</label>
          <input
            id={`${id}-udid`}
            autoComplete="off"
            spellCheck={false}
            value={udid}
            disabled={!!udidOff}
            aria-invalid={!!udidProblem || undefined}
            aria-describedby={`${id}-udid-hint`}
            placeholder="{{secret.IPAD_UDID}}"
            onChange={event => onChange(withIPadUDID(config, event.target.value))}
          />
          <span id={`${id}-udid-hint`}>
            {udidProblem && <span className="field-error">{udidProblem}</span>}
            <span className="field-hint">
              {udidOff || udidHint}
            </span>
            {udidReferences.length > 0 && (
              <span className="field-hint" data-secret-reference-note>
                References project secret {udidReferences.join(', ')}, resolved at run time.
              </span>
            )}
          </span>
        </div>
        <div className="runtime-field-with-tip" data-override-path="config.appium.capabilities">
          <label htmlFor={`${id}-bundle`}>App bundle ID</label>
          <input
            id={`${id}-bundle`}
            autoComplete="off"
            spellCheck={false}
            value={ipadBundleID(config)}
            aria-describedby={`${id}-bundle-hint`}
            placeholder="com.example.shop"
            onChange={event => onChange(withIPadBundleID(config, event.target.value))}
          />
          <span id={`${id}-bundle-hint`} className="field-hint">The app as installed on the iPad.</span>
        </div>
        <div className="full-width" data-override-path="config.appium.capabilities">
          <label className="checkbox-label">
            <input
              type="checkbox"
              checked={capabilitySwitchedOn(config.capabilities, 'noReset')}
              aria-describedby={`${id}-keep-hint`}
              onChange={event => onChange(withIPadKeepSignedIn(config, event.target.checked))}
            />
            <span>Keep the app signed in</span>
          </label>
          <span id={`${id}-keep-hint`}>
            {warning && <span className="field-error">{warning}</span>}
            <span className="field-hint">Keeps the installed app and its sign-in between sessions (appium:noReset).{!cloud && ' Sign in on the iPad by hand first.'}</span>
          </span>
        </div>
        <div className="full-width" data-override-path="config.appium.evidence.video">
          <label className="checkbox-label">
            <input
              type="checkbox"
              checked={video}
              aria-describedby={`${id}-video-hint`}
              onChange={event => onChange({ ...config, evidence: appiumEvidenceWith(config.evidence, { video: event.target.checked || undefined }) })}
            />
            <span>Record the screen</span>
          </label>
          <AppiumVideoNote id={`${id}-video-hint`} cloud={!!cloud} />
        </div>
        {!cloud && <span className="full-width field-hint">
          The first start on an iPad builds a helper app and can take minutes. If it times out, set Session start timeout (under Advanced, in Transport &amp; connections) to 600000 ms. Opening time counts as the group&apos;s run time, so give the group that long on top of what it measures. Signing settings such as appium:xcodeOrgId go in Capabilities (under Advanced, in Protocol behavior &amp; session); Help, Held iPads has a complete example.
        </span>}
      </div>
    </div>
  )
}
