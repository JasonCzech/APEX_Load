import { useId, useRef, useState, type ReactNode } from 'react'

import type { AppiumConfig } from '../types/scripts'
import {
  IPAD_SIGNING_IDENTITY, ipadAppDataWarning, ipadAppIDFollows, ipadBundleID, ipadCapability, ipadUDID, ipadUnopenedAppID, capabilitySwitchedOn, withIPadBundleID, withIPadKeepSignedIn,
  withIPadProvisioning, withIPadSigning, withIPadTeamID, withIPadUDID,
} from './appiumIPadModel'
import { APPIUM_EVIDENCE_RETENTION_NOTE, appiumDeviceCloud, appiumEvidenceWith } from './appiumRuntimeModel'
import { preserveWorkspaceScopeHref } from '../workspaceScopeHref'
import { secretReferenceNames } from './protocolRuntimeOptions'

/** Where the guide says how to set up a held iPad; a new tab keeps the script being edited. */
const HELD_IPADS_HELP = '#/docs?guide=user-guide&article=scenarios&section=held-ipads'

const SECRETS_PAGE = '#/shared-assets?section=secrets'

/** The XCUITest capabilities that sign WebDriverAgent for a real iPad. */
const SIGNING_FIELDS = [
  { name: 'xcodeOrgId', label: 'Apple team ID', placeholder: 'ABCDE12345', hint: 'Your team in Apple Developer (appium:xcodeOrgId).' },
  { name: 'xcodeSigningId', label: 'Signing identity', placeholder: IPAD_SIGNING_IDENTITY, hint: 'Filled in as Apple Development when you enter a team ID (appium:xcodeSigningId).' },
  { name: 'updatedWDABundleId', label: 'WebDriverAgent bundle ID', placeholder: 'com.example.webdriveragent', hint: 'A bundle ID of your own that no other app has (appium:updatedWDABundleId).' },
  { name: 'derivedDataPath', label: 'WebDriverAgent build folder', placeholder: '/Users/YOUR_MAC_ACCOUNT/apex-webdriveragent', hint: 'A fixed folder on the Mac for the built helper app (appium:derivedDataPath).' },
]

/** What a video shows and, outside a device cloud, what a real iPad needs for one. */
export function AppiumVideoNote({ id, cloud }: { id: string; cloud: boolean }) {
  return (
    <span id={id} className="field-hint">
      The video shows everything on the screen, the sign-in and notifications too, so use synthetic data and a test account. {APPIUM_EVIDENCE_RETENTION_NOTE}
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
export default function AppiumIPadSetup({ config, connection, localChosen, capabilitiesBroken = false, onChange }: {
  config: AppiumConfig
  /** The Appium server URL and device provider fields. */
  connection: ReactNode
  /** The setup picked the Local provider for the author. */
  localChosen: boolean
  /** The Capabilities JSON does not parse yet: the fields that write there wait, so that draft is not replaced. */
  capabilitiesBroken?: boolean
  onChange: (config: AppiumConfig) => void
}) {
  const id = useId()
  const bundleField = useRef<HTMLInputElement>(null)
  // The App ID as the bundle ID field was entered: clearing the field brings it back. follows: typing changes both.
  const edited = useRef<{ appID?: string; follows: boolean }>({ follows: false })
  const [usedAppID, setUsedAppID] = useState('')
  const provider = (config.provider?.name || '').trim().toLowerCase()
  const cloud = appiumDeviceCloud(provider)
  const udid = ipadUDID(config)
  const listed = (config.devices?.length ?? 0) > 0
  const unopenedAppID = ipadUnopenedAppID(config)
  const teamNeedsIdentity = !!ipadCapability(config, 'xcodeOrgId') && !ipadCapability(config, 'xcodeSigningId')
  const udidReferences = secretReferenceNames(udid)
  const udidOff = !udid && (listed
    ? 'This script has a device list, so each device has its own UDID: see Devices under Advanced.'
    : provider === 'browserstack'
      ? 'BrowserStack chooses a device by its name, not by UDID: name it under Advanced, in Devices or Device cloud options.'
      : '')
  const udidHint = cloud
    ? `${cloud.label} chooses the device. Leave this blank unless its documentation asks for a UDID.`
    : 'Save the UDID as a project secret (link below) and write it here as {{secret.IPAD_UDID}}. To find it, connect the iPad and open Window > Devices and Simulators in Xcode: it is the Identifier.'
  const udidProblem = listed && udid
    ? 'Remove this UDID: the device list names each device.'
    : udid.trim().toLowerCase() === 'auto'
      ? "auto can open a simulator: enter the iPad's UDID."
      : !udid && !udidOff && provider === 'local'
        ? "Enter the iPad's UDID. The Local provider needs it, or Appium would open a simulator."
        : ''
  const warning = ipadAppDataWarning(config)
  const video = config.evidence?.video === true

  const fillFromAppID = () => {
    onChange(withIPadBundleID(config, unopenedAppID))
    setUsedAppID(unopenedAppID)
    // The button goes away with this change; focus moves to the field it filled.
    bundleField.current?.focus()
    edited.current = { appID: unopenedAppID, follows: true }
  }

  return (
    <div className="appium-ipad-setup" role="group" aria-labelledby={`${id}-title`}>
      <h5 id={`${id}-title`}>iPad setup</h5>
      <div className="form-grid">
        {connection}
        <span className="full-width field-hint" role="status">
          {localChosen && provider === 'local' && 'Device provider set to Local, because the script names the iPad by its UDID. Change it above if something else chooses the device.'}
        </span>
        {capabilitiesBroken && (
          <span id={`${id}-blocked`} className="full-width field-error">
            Capabilities (JSON), under Advanced, does not parse yet. Fix it first: the fields below write there.
          </span>
        )}
        <div className="runtime-field-with-tip">
          <label htmlFor={`${id}-udid`}>iPad UDID</label>
          <input
            id={`${id}-udid`}
            autoComplete="off"
            spellCheck={false}
            value={udid}
            disabled={!!udidOff || capabilitiesBroken}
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
            {!udidOff && !cloud && (
              <a className="field-hint" href={preserveWorkspaceScopeHref(SECRETS_PAGE, window.location.hash)} target="_blank" rel="noreferrer">Shared assets: Secrets</a>
            )}
            {udidReferences.length > 0 && (
              <span className="field-hint" data-secret-reference-note>
                References project secret {udidReferences.join(', ')}, resolved at run time.
              </span>
            )}
          </span>
        </div>
        <div className="runtime-field-with-tip">
          <label htmlFor={`${id}-bundle`}>App bundle ID</label>
          <input
            ref={bundleField}
            id={`${id}-bundle`}
            autoComplete="off"
            spellCheck={false}
            value={ipadBundleID(config)}
            disabled={capabilitiesBroken}
            aria-describedby={`${id}-bundle-hint`}
            placeholder="com.example.shop"
            onFocus={() => { edited.current = { appID: config.app?.id, follows: ipadAppIDFollows(config) } }}
            onChange={event => onChange(withIPadBundleID(config, event.target.value, edited.current))}
          />
          {unopenedAppID && (
            <span className="field-hint" data-unopened-app>
              The App ID {unopenedAppID} does not open the app by itself.{' '}
              <button type="button" className="btn btn-secondary btn-sm" disabled={capabilitiesBroken} onClick={fillFromAppID}>Use it as App bundle ID</button>
            </span>
          )}
          <span className="sr-only" role="status" data-app-id-used>
            {usedAppID && usedAppID === ipadBundleID(config) && `App bundle ID set to ${usedAppID}.`}
          </span>
          <span id={`${id}-bundle-hint`} className="field-hint">
            The app as installed on the iPad; without it the session opens on the Home screen, unless the script names an app file or a step opens the app. To find it, ask the app&apos;s developers{!cloud && ', or run on the Mac: xcrun devicectl device info apps --include-all-apps --device followed by the UDID'}.
          </span>
        </div>
        <div className="full-width">
          <label className="checkbox-label">
            <input
              type="checkbox"
              disabled={capabilitiesBroken}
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
            <span>Record the device screen</span>
          </label>
          <AppiumVideoNote id={`${id}-video-hint`} cloud={!!cloud} />
        </div>
        {!cloud && (
          <div className="full-width" role="group" aria-labelledby={`${id}-signing`}>
            <h6 id={`${id}-signing`}>Signing (real iPad)</h6>
            <span className="field-hint">A real iPad needs these so Appium can sign its helper app, WebDriverAgent. A simulator needs none.</span>
            <div className="form-grid">
              {SIGNING_FIELDS.map(field => (
                <div key={field.name} className="runtime-field-with-tip">
                  <label htmlFor={`${id}-${field.name}`}>{field.label}</label>
                  <input
                    id={`${id}-${field.name}`}
                    autoComplete="off"
                    spellCheck={false}
                    value={ipadCapability(config, field.name)}
                    disabled={capabilitiesBroken}
                    aria-describedby={`${id}-${field.name}-hint`}
                    placeholder={field.placeholder}
                    onChange={event => onChange(field.name === 'xcodeOrgId' ? withIPadTeamID(config, event.target.value) : withIPadSigning(config, field.name, event.target.value))}
                  />
                  <span id={`${id}-${field.name}-hint`}>
                    {field.name === 'xcodeSigningId' && teamNeedsIdentity && <span className="field-error">A team ID counts only together with a signing identity.</span>}
                    <span className="field-hint">{field.hint}</span>
                  </span>
                </div>
              ))}
              <div className="full-width">
                <label className="checkbox-label">
                  <input
                    type="checkbox"
                    disabled={capabilitiesBroken}
                    checked={capabilitySwitchedOn(config.capabilities, 'allowProvisioningDeviceRegistration')}
                    aria-describedby={`${id}-register-hint`}
                    onChange={event => onChange(withIPadProvisioning(config, event.target.checked))}
                  />
                  <span>Let Xcode register this iPad (first start only)</span>
                </label>
                <span id={`${id}-register-hint`} className="field-hint">
                  Lets Xcode create the signing profile. It can also add the iPad to your Apple team. Clear it after the first session.
                </span>
              </div>
            </div>
          </div>
        )}
        {!cloud && <span className="full-width field-hint">
          The first start on an iPad builds a helper app and can take minutes. For it, set Session start timeout (under Advanced, in Transport &amp; connections) to 600000 ms: the build then gets more time too, unless Capabilities set appium:wdaLaunchTimeout. Opening time counts as the group&apos;s run time, so give the group that long on top of what it measures. Help, Held iPads has a complete example and the settings for later runs.
        </span>}
      </div>
    </div>
  )
}
