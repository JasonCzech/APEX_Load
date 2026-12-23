import './DeviceListEditor.css'
import { useEffect, useId, useRef, useState } from 'react'
import type { AppiumDevice } from '../types/scripts'
import {
  deviceFieldLabel, deviceFieldsForProvider, deviceListProblems, keptDeviceText, KOBITON_DEVICE_GROUPS, maskedDeviceTag, MAX_DEVICE_FIELD_LENGTH, MAX_GROUP_DEVICES,
  type AppiumDeviceField,
} from './deviceListModel'

const FIELD_PLACEHOLDERS: Readonly<Partial<Record<AppiumDeviceField, string>>> = {
  name: 'Galaxy S24 or iPad Air',
  platform_version: '14 or 26.1',
  udid: 'emulator-5554 or {{secret.IPAD_UDID}}',
}

export interface DeviceListEditorProps {
  devices: AppiumDevice[]
  /** Hand back the whole list (an empty one when the last device is removed). */
  onChange: (next: AppiumDevice[]) => void
  /** The effective provider name; its fields are the ones offered. */
  provider?: string
  /** The effective capabilities and provider options, which must not also choose a device. */
  capabilities?: Record<string, unknown>
  options?: Record<string, unknown>
  rowClassName?: string
}

type FocusTarget = 'first' | 'up' | 'down' | AppiumDeviceField

/** How the announcement of a move names a device: its name, never its udid. */
function movedDeviceName(device: AppiumDevice, position: number): string {
  const name = (device.name ?? '').trim()
  return name && !maskedDeviceTag(name) ? name : `Device ${position}`
}

/**
 * The one editor of config.appium.devices, shared by the script editor, the
 * runtime override tab and the import review. The order decides which VUser
 * opens which device, so a row can move. A masked udid or name reads "device
 * a1b2c3 (kept)" and stays in the list as the server sent it until it is
 * replaced.
 */
export default function DeviceListEditor({ devices, onChange, provider, capabilities, options, rowClassName = 'scenario-browser-grid' }: DeviceListEditorProps) {
  const id = useId()
  const accepted = deviceFieldsForProvider(provider)
  const rows = useRef<Array<HTMLDivElement | null>>([])
  const addButton = useRef<HTMLButtonElement>(null)
  // Rows are told apart by position only, so focus follows a device by hand:
  // the target is set with the change and taken once the new list renders.
  const nextFocus = useRef<{ index: number; target: FocusTarget } | null>(null)
  const [moved, setMoved] = useState('')
  // The masked text the last Replace removed, until the list changes shape.
  const [replaced, setReplaced] = useState<{ index: number; field: AppiumDeviceField; text: string } | null>(null)

  useEffect(() => {
    const next = nextFocus.current
    if (!next) return
    nextFocus.current = null
    const row = rows.current[next.index]
    const first = row?.querySelector<HTMLElement>('input, select')
    const wanted = next.target === 'first' ? first : row?.querySelector<HTMLElement>(`[data-device-control="${next.target}"]`)
    const target = wanted && !wanted.matches(':disabled')
      ? wanted
      : next.target === 'up' || next.target === 'down'
        ? row?.querySelector<HTMLElement>(`[data-device-control="${next.target === 'up' ? 'down' : 'up'}"]`)
        : first
    ;(target ?? addButton.current)?.focus()
  }, [devices])

  const patch = (index: number, field: AppiumDeviceField, text: string) => onChange(devices.map((device, position) => {
    if (position !== index) return device
    const next = { ...device, [field]: text }
    if (text === '') delete next[field]
    return next
  }))
  const type = (index: number, field: AppiumDeviceField, text: string) => {
    // Clearing a field the provider does not take removes its input.
    if (text === '' && !accepted.includes(field)) nextFocus.current = { index, target: 'first' }
    patch(index, field, text)
  }
  const replace = (index: number, field: AppiumDeviceField, text: string) => {
    setReplaced(accepted.includes(field) ? { index, field, text } : null)
    nextFocus.current = { index, target: field }
    patch(index, field, '')
  }
  const keep = (index: number, field: AppiumDeviceField, text: string) => {
    setReplaced(null)
    nextFocus.current = { index, target: field }
    patch(index, field, text)
  }
  const reshape = (next: AppiumDevice[], focus: { index: number; target: FocusTarget }, message: string) => {
    setReplaced(null)
    setMoved(message)
    nextFocus.current = focus
    onChange(next)
  }
  const move = (index: number, by: -1 | 1) => {
    const next = [...devices]
    ;[next[index], next[index + by]] = [next[index + by], next[index]]
    reshape(next, { index: index + by, target: by < 0 ? 'up' : 'down' }, `${movedDeviceName(devices[index], index + 1)} is now device ${index + by + 1} of ${devices.length}.`)
  }
  const remove = (index: number) => {
    const next = devices.filter((_, position) => position !== index)
    reshape(next, { index: Math.min(index, next.length - 1), target: 'first' }, `Device ${index + 1} removed. ${next.length} left.`)
  }
  const problems = deviceListProblems(devices, { provider, capabilities, options })
  const problemId = (position: number) => `${id}-problem-${position}`
  return (
    <>
      {devices.map((device, index) => {
        const row = `Device ${index + 1}`
        // A field the provider does not take stays visible while it is set, so it can be cleared.
        const fields = (['name', 'platform_version', 'udid', 'group'] as const).filter(field => accepted.includes(field) || device[field])
        return (
          <div className={`${rowClassName} device-list-row`} key={`device-${index}`} role="group" aria-label={row} ref={element => { rows.current[index] = element }}>
            {fields.map(field => {
              const label = deviceFieldLabel(field)
              const text = device[field] ?? ''
              const tag = field === 'name' || field === 'udid' ? maskedDeviceTag(text) : undefined
              // An entry that names no device describes all its fields, but none of them is wrong.
              const described = problems.flatMap((problem, position) => problem.device === index && (problem.field ?? field) === field ? [problemId(position)] : [])
              const control = {
                className: 'settings-input',
                'aria-label': `${row} ${label}`,
                'aria-invalid': problems.some(problem => problem.device === index && problem.field === field) || undefined,
                'aria-describedby': described.join(' ') || undefined,
                'data-device-control': field,
              }
              if (tag) {
                const action = accepted.includes(field) ? 'Replace' : 'Clear'
                return (
                  <div key={field} className="device-list-kept">
                    <label>
                      <span>{label}</span>
                      <input {...control} type="text" readOnly value={keptDeviceText(tag)} />
                    </label>
                    <button type="button" className="link-button runtime-override-action-link" aria-label={`${action} ${row} ${label}`} onClick={() => replace(index, field, text)}>{action}</button>
                  </div>
                )
              }
              if (field === 'group') {
                const chosen = KOBITON_DEVICE_GROUPS.find(name => name === text.trim().toUpperCase())
                return (
                  <label key={field}>
                    <span>{label}</span>
                    <select {...control} value={chosen ?? text} onChange={event => type(index, field, event.target.value)}>
                      <option value="">Not set</option>
                      {KOBITON_DEVICE_GROUPS.map(name => <option key={name} value={name}>{name}</option>)}
                      {text && !chosen && <option value={text}>{text}</option>}
                    </select>
                  </label>
                )
              }
              const kept = replaced?.index === index && replaced.field === field ? replaced.text : undefined
              const input = (
                <label key={field}>
                  <span>{label}</span>
                  <input
                    {...control}
                    type="text"
                    autoComplete="off"
                    spellCheck={false}
                    maxLength={MAX_DEVICE_FIELD_LENGTH}
                    value={text}
                    placeholder={FIELD_PLACEHOLDERS[field]}
                    onChange={event => type(index, field, event.target.value)}
                  />
                </label>
              )
              return kept === undefined ? input : (
                <div key={field} className="device-list-kept">
                  {input}
                  <button type="button" className="link-button runtime-override-action-link" aria-label={`Keep device ${maskedDeviceTag(kept)} as ${row} ${label}`} onClick={() => keep(index, field, kept)}>Keep device {maskedDeviceTag(kept)}</button>
                </div>
              )
            })}
            <div className="device-list-actions">
              <button type="button" className="btn btn-secondary btn-sm" data-device-control="up" disabled={index === 0} aria-label={`Move ${row} up`} onClick={() => move(index, -1)}>Move up</button>
              <button type="button" className="btn btn-secondary btn-sm" data-device-control="down" disabled={index === devices.length - 1} aria-label={`Move ${row} down`} onClick={() => move(index, 1)}>Move down</button>
              <button type="button" className="btn btn-secondary btn-sm" aria-label={`Remove ${row}`} onClick={() => remove(index)}>Remove</button>
            </div>
          </div>
        )
      })}
      {problems.length > 0 && (
        <ul className="device-list-problems">
          {problems.map((problem, position) => <li key={problem.text} id={problemId(position)}>{problem.text}</li>)}
        </ul>
      )}
      <button ref={addButton} type="button" className="btn btn-secondary btn-sm" disabled={devices.length >= MAX_GROUP_DEVICES} onClick={() => reshape([...devices, {}], { index: devices.length, target: 'first' }, '')}>Add device</button>
      <span className="sr-only" role="status">{moved}</span>
    </>
  )
}
