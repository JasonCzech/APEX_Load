// @vitest-environment jsdom

import { act, useState, type ReactElement } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import type { ScriptDefinition } from '../types/scripts'
import { HttpTransportRuntimeSection } from './ScriptRuntimeSettingsHttpSection'
import { GrpcRuntimeSection } from './ScriptRuntimeSettingsNativeSections'
import { WebRuntimeCompatibilitySection, type RuntimeSettingsSectionProps } from './ScriptRuntimeSettingsProtocolSections'
import { transitionScriptProtocol } from './scriptEditorRuntimeSettingsModel'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

let container: HTMLDivElement
let root: Root
let latest: ScriptDefinition

beforeEach(() => {
  container = document.createElement('div')
  document.body.appendChild(container)
  root = createRoot(container)
})

afterEach(() => {
  act(() => root.unmount())
  container.remove()
})

// Mirrors ScriptEditor.updateField: a dot path write that creates missing parents.
function setPath(script: ScriptDefinition, path: string, value: unknown): ScriptDefinition {
  const next = JSON.parse(JSON.stringify(script)) as ScriptDefinition
  const keys = path.split('.')
  let obj = next as unknown as Record<string, unknown>
  for (let i = 0; i < keys.length - 1; i++) {
    const current = obj[keys[i]]
    if (!current || typeof current !== 'object' || Array.isArray(current)) obj[keys[i]] = {}
    obj = obj[keys[i]] as Record<string, unknown>
  }
  obj[keys[keys.length - 1]] = value
  return JSON.parse(JSON.stringify(next)) as ScriptDefinition
}

type Section = (props: RuntimeSettingsSectionProps) => ReactElement

function Harness({ initial, render }: { initial: ScriptDefinition; render: (props: RuntimeSettingsSectionProps) => ReactElement }) {
  const [script, setScript] = useState(initial)
  latest = script
  return render({
    script,
    sectionIsActive: () => true,
    onSelectSection: () => {},
    onUpdateField: (path, value) => setScript(prev => setPath(prev, path, value)),
  })
}

function mount(initial: ScriptDefinition, Component: Section) {
  act(() => root.render(<Harness initial={initial} render={props => <Component {...props} />} />))
}

function script(protocol: string, config: Partial<ScriptDefinition['config']> = {}): ScriptDefinition {
  return { name: 'Typed', version: '1.0', protocol, actions: [], config: { base_url: 'https://app.example.test', ...config } }
}

/** Types one character at a time at the end of the field, as a keyboard does. */
function typeKeys(element: HTMLInputElement | HTMLTextAreaElement, text: string) {
  const prototype = element instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
  for (const character of text) {
    act(() => {
      Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, element.value + character)
      element.dispatchEvent(new Event('input', { bubbles: true }))
    })
  }
}

function byPlaceholder<T extends HTMLElement>(placeholder: string): T {
  const node = Array.from(container.querySelectorAll<T>('textarea, input')).find(candidate => candidate.getAttribute('placeholder') === placeholder)
  expect(node, placeholder).toBeTruthy()
  return node as T
}

const WebRuntime: Section = props => <WebRuntimeCompatibilitySection {...props} httpProxyMode="default" httpProxySummary="Default" />

describe('Author list and pair inputs typed one key at a time', () => {
  it('stores additional attributes typed as name=value lines', () => {
    mount(script('http', { web_runtime: {} }), WebRuntime)
    const attributes = byPlaceholder<HTMLTextAreaElement>('env=perf\nregion=east')
    typeKeys(attributes, 'env=perf\nregion=east')
    expect(attributes.value).toBe('env=perf\nregion=east')
    expect(latest.config.web_runtime?.additional_attributes).toEqual({ env: 'perf', region: 'east' })
  })

  it('stores two download-filter hosts and two source IPs typed with Enter', () => {
    mount(script('http', { web_runtime: {} }), WebRuntime)
    typeKeys(byPlaceholder<HTMLTextAreaElement>('cdn.example.test\nmetrics.example.test'), 'a.test\nb.test')
    expect(latest.config.web_runtime?.download_filters?.hosts).toEqual(['a.test', 'b.test'])
    typeKeys(container.querySelector<HTMLTextAreaElement>('textarea[aria-label="Source IP pool"]')!, '10.0.0.5\n10.0.0.6')
    expect(latest.config.web_runtime?.source_ips).toEqual(['10.0.0.5', '10.0.0.6'])
  })

  it('stores a DFE transform with options typed after a space', () => {
    mount(script('http', { web_runtime: {} }), WebRuntime)
    typeKeys(byPlaceholder<HTMLTextAreaElement>('base64\ngzip mode=decode\njson_to_xml'), 'gzip mode=decode\nbase64')
    expect(latest.config.web_runtime?.data_formatting?.chain).toEqual([{ type: 'gzip', options: { mode: 'decode' } }, { type: 'base64' }])
  })

  it('edits content checks as rows, so text is stored as typed and other checks keep every byte', () => {
    mount(script('http', { web_runtime: { content_checks: [{ text: 'a|b', scope: 'any_response', fail_if_found: true }, { text: 'x', left_boundary: 'Total: ', scope: 'any_response', fail_if_found: true }] } }), WebRuntime)
    const second = container.querySelector<HTMLInputElement>('input[aria-label="Content check 2 text"]')!
    typeKeys(second, 'y')
    expect(latest.config.web_runtime?.content_checks).toEqual([
      { text: 'a|b', scope: 'any_response', fail_if_found: true },
      { text: 'xy', left_boundary: 'Total: ', scope: 'any_response', fail_if_found: true },
    ])

    act(() => Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add content check')!.click())
    typeKeys(container.querySelector<HTMLInputElement>('input[aria-label="Content check 3 text"]')!, 'Access Denied')
    expect(latest.config.web_runtime?.content_checks?.[2]).toEqual({ text: 'Access Denied', scope: 'any_response', fail_if_found: true })
    expect(container.querySelector('textarea[placeholder="Access Denied|any_response|true"]')).toBeNull()
  })

  it('keeps a stored scope the list does not offer selected', () => {
    mount(script('http', { web_runtime: { content_checks: [{ text: 'FatalError', scope: 'body_only', fail_if_found: true, left_boundary: '<msg>', right_boundary: '</msg>', case_insensitive: true }] } }), WebRuntime)
    const scope = container.querySelector<HTMLSelectElement>('select[aria-label="Content check 1 scope"]')!
    expect(scope.value).toBe('body_only')
    const failIfFound = Array.from(container.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')).find(input => input.closest('label')?.textContent?.includes('Fail if found'))!
    act(() => failIfFound.click())
    expect(latest.config.web_runtime?.content_checks).toEqual([{ text: 'FatalError', scope: 'body_only', fail_if_found: false, left_boundary: '<msg>', right_boundary: '</msg>', case_insensitive: true }])
  })

  it('stores two proxy bypass hosts typed with Enter', () => {
    mount(script('http', { http: { proxy_mode: 'custom', proxy: {} } }), props => <HttpTransportRuntimeSection {...props} httpTransportTabs={['proxy']} />)
    typeKeys(byPlaceholder<HTMLTextAreaElement>('localhost\n*.internal.example.com'), 'localhost\n*.corp.test')
    expect(latest.config.http?.proxy?.no_proxy).toEqual(['localhost', '*.corp.test'])
  })

  it('stores two HTTP replay MIME types typed with Enter', () => {
    mount(script('http', { http: {} }), props => <HttpTransportRuntimeSection {...props} httpTransportTabs={['session_cache']} />)
    const list = Array.from(container.querySelectorAll('label')).find(label => label.textContent?.startsWith('Do not cache MIME types'))!.querySelector('textarea')!
    typeKeys(list, 'text/html\nimage/png')
    expect(latest.config.http?.cache_excluded_mime_types).toEqual(['text/html', 'image/png'])
  })
})

describe('Author gRPC section', () => {
  it('stores two proto files typed one per line', () => {
    mount(script('grpc', { grpc: { use_reflection: false } }), GrpcRuntimeSection)
    const protoFiles = container.querySelector<HTMLTextAreaElement>('[data-catalog-path="config.grpc.proto_files"] textarea')!
    typeKeys(protoFiles, 'a.proto\nb.proto')
    expect(latest.config.grpc?.proto_files).toEqual(['a.proto', 'b.proto'])
  })

  it('shows an unset receive limit as empty with the 8 MiB adapter default, bounded by it', () => {
    mount(script('grpc', { grpc: { use_reflection: true } }), GrpcRuntimeSection)
    const limit = container.querySelector<HTMLInputElement>('[data-catalog-path="config.grpc.max_recv_msg_size"] input')!
    expect(limit.value).toBe('')
    expect(limit.placeholder).toContain('8388608')
    expect(limit.max).toBe('8388608')
    typeKeys(limit, '1024')
    expect(latest.config.grpc?.max_recv_msg_size).toBe(1024)
  })

  it('keeps proto files and an unset receive limit when the protocol switches away and back', () => {
    const grpc = script('grpc', { grpc: { use_reflection: false, proto_files: ['orders.proto'] } })
    const http = transitionScriptProtocol(grpc, 'http').script
    const back = transitionScriptProtocol(http, 'grpc').script
    expect(back.config.grpc?.proto_files).toEqual(['orders.proto'])
    expect(back.config.grpc?.max_recv_msg_size).toBeUndefined()
  })
})
