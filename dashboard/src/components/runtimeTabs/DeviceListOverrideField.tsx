import { useEffect, useRef } from 'react'

import type { AppiumDevice } from '../../types/scripts'
import DeviceListEditor, { type DeviceListEditorProps } from '../DeviceListEditor'
import { describeDeviceList } from '../deviceListModel'
import { INHERIT_NOT_SET, inheritLabel } from '../runtimeFieldParsers'

interface Props extends Pick<DeviceListEditorProps, 'provider' | 'capabilities' | 'options'> {
  label: string
  inherited: AppiumDevice[]
  /** This layer's own list; undefined while it inherits. */
  listed?: AppiumDevice[]
  onChange: (next: AppiumDevice[]) => void
}

/** config.appium.devices in an override row: inherit, override the whole list, or hold an explicit empty one. */
export default function DeviceListOverrideField({ label, inherited, listed, onChange, ...editor }: Props) {
  const field = useRef<HTMLDivElement>(null)
  // The buttons that start an override go away with it: focus moves to the editor's first control.
  const started = useRef(false)
  const overridden = listed !== undefined
  useEffect(() => {
    if (overridden && started.current) field.current?.querySelector<HTMLElement>('input, select, button')?.focus()
    started.current = false
  }, [overridden])
  const start = (devices: AppiumDevice[]) => {
    started.current = true
    onChange(devices)
  }
  return (
    <div ref={field} className="runtime-override-input-field" role="group" aria-label={label}>
      <span className="device-list-heading">{label}</span>
      {overridden ? (
        <>
          {listed.length === 0 && <span className="form-hint">No device list (overrides inherited): every VUser opens the device the capabilities name.</span>}
          <DeviceListEditor devices={listed} onChange={onChange} {...editor} />
        </>
      ) : (
        <>
          <span className="form-hint">{inherited.length > 0 ? inheritLabel(describeDeviceList(inherited)) : INHERIT_NOT_SET}</span>
          <button type="button" className="link-button runtime-override-action-link" onClick={() => start(inherited.length > 0 ? inherited : [{}])}>
            {inherited.length > 0 ? 'Edit for this layer' : 'Add a device list'}
          </button>
          {inherited.length > 0 && (
            <button type="button" className="link-button runtime-override-secret-clear" aria-label={`Override with no entries (${label})`} onClick={() => start([])}>
              Override with no entries
            </button>
          )}
        </>
      )}
    </div>
  )
}
