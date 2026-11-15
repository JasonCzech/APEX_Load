// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import { HTTPReplayPolicyFields } from './HTTPReplayPolicyFields'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

it('edits each policy and preserves explicit zero overrides', () => {
 const container = document.createElement('div'); document.body.appendChild(container)
 const root = createRoot(container); const onChange = vi.fn()
 try {
  act(() => root.render(<>{(['timeouts', 'connection', 'session'] as const).map(section => <HTTPReplayPolicyFields key={section} section={section} value={{ page_timeout_ms: 500000, cache_max_unused_iterations: 1, ip_version: 'auto', html_parse_mode: 'text', cache_excluded_mime_types: ['text/xml'] }} inherited={{ page_timeout_ms: 300000 }} onChange={onChange} />)}</>))
  const edit = (label: string, value: string) => {
   const element = [...container.querySelectorAll('label')].find(el => el.textContent?.startsWith(label))!.querySelector('input, select, textarea')!
   const prototype = element instanceof HTMLSelectElement ? HTMLSelectElement.prototype : element instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
   act(() => { Object.getOwnPropertyDescriptor(prototype, 'value')!.set!.call(element, value); element.dispatchEvent(new Event('change', { bubbles: true })) })
  }
  edit('Response read buffer', '12288'); expect(onChange).toHaveBeenLastCalledWith({ receive_buffer_bytes: 12288 })
  edit('Meta-refresh limit', '2'); expect(onChange).toHaveBeenLastCalledWith({ max_meta_refresh: 2 })
  edit('Content-check error match limit', '10'); expect(onChange).toHaveBeenLastCalledWith({ content_check_error_limit: 10 })
  edit('Whole-page timeout', '0'); expect(onChange).toHaveBeenLastCalledWith({ page_timeout_ms: 0 })
  edit('Whole-page timeout', ''); expect(onChange).toHaveBeenLastCalledWith({ page_timeout_ms: undefined })
  edit('Digest authentication delay', '0'); expect(onChange).toHaveBeenLastCalledWith({ challenge_delay_ms: 0 })
  for (const [label, key] of [['HTTP errors as warnings', 'http_errors_as_warnings'], ['Fail on non-critical resource errors', 'fail_noncritical_resources'], ['Resource timeouts as warnings', 'resource_timeout_as_warning'], ['Legacy HTML checks', 'legacy_html_checks'], ['Per-VUser DNS cache', 'dns_cache']]) {
   edit(label, 'false'); expect(onChange).toHaveBeenLastCalledWith({ [key]: false })
   edit(label, ''); expect(onChange).toHaveBeenLastCalledWith({ [key]: undefined })
  }
  edit('IP family', 'ipv6'); expect(onChange).toHaveBeenLastCalledWith({ ip_version: 'ipv6' })
  edit('Unused iterations', '2'); expect(onChange).toHaveBeenLastCalledWith({ cache_max_unused_iterations: 2 })
  edit('Discover HTML resources', 'any'); expect(onChange).toHaveBeenLastCalledWith({ html_parse_mode: 'any' })
  edit('Aura actions that failed in the recording', 'accept_recorded'); expect(onChange).toHaveBeenLastCalledWith({ aura_recorded_failures: 'accept_recorded' })
  edit('Aura actions that failed in the recording', ''); expect(onChange).toHaveBeenLastCalledWith({ aura_recorded_failures: undefined })
  // On an override layer an emptied list inherits again.
  edit('Do not cache MIME types', ''); expect(onChange).toHaveBeenLastCalledWith({ cache_excluded_mime_types: undefined })
  edit('Do not discover resources', 'text/xml\ntext/plain'); expect(onChange).toHaveBeenLastCalledWith({ html_excluded_mime_types: ['text/xml', 'text/plain'] })
 } finally { act(() => root.unmount()); container.remove() }
})

it('names an inherited policy by the value it resolves to, in the option\'s own words', () => {
 const container = document.createElement('div'); document.body.appendChild(container)
 const root = createRoot(container)
 const inheritOption = (label: string) => [...container.querySelectorAll('label')].find(el => el.textContent?.startsWith(label))!.querySelector('option[value=""]')!.textContent
 try {
  act(() => root.render(<>{(['connection', 'session'] as const).map(section => <HTTPReplayPolicyFields key={section} section={section} inherited={{ legacy_html_checks: false, ip_version: 'ipv6', aura_recorded_failures: 'accept_recorded', html_parse_mode: 'text' }} onChange={() => {}} />)}</>))
  // Nothing below sets these: the catalog default resolves them.
  expect(inheritOption('Per-VUser DNS cache')).toBe('Inherit (Disabled)')
  expect(inheritOption('HTTP errors as warnings')).toBe('Inherit (Disabled)')
  // No default either: unset has its own documented meaning.
  expect(inheritOption('Fail on non-critical resource errors')).toBe('Inherit (not set)')
  expect(inheritOption('Legacy HTML checks')).toBe('Inherit (Disabled)')
  expect(inheritOption('IP family')).toBe('Inherit (IPv6)')
  expect(inheritOption('Aura actions that failed in the recording')).toBe('Inherit (Accept the recorded outcome)')
  expect(inheritOption('Discover HTML resources in')).toBe('Inherit (Text except text/xml)')
  act(() => root.render(<HTTPReplayPolicyFields section="connection" inherited={{}} onChange={() => {}} />))
  expect(inheritOption('IP family')).toBe('Inherit (Automatic)')
  const labels = [...container.querySelectorAll('option[value=""]')].map(option => option.textContent)
  expect(labels.filter(label => /^Inherit( \((default|enabled|disabled|auto)\))?$/.test(label ?? ''))).toEqual([])
 } finally { act(() => root.unmount()); container.remove() }
})

it('keeps an emptied MIME list empty in the script editor, and offers an explicit empty list over an inherited one', () => {
 const container = document.createElement('div'); document.body.appendChild(container)
 const root = createRoot(container); const onChange = vi.fn()
 const textarea = (label: string) => [...container.querySelectorAll('label')].find(el => el.textContent?.startsWith(label))!.querySelector('textarea')!
 const erase = (element: HTMLTextAreaElement) => act(() => { Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(element, ''); element.dispatchEvent(new Event('change', { bubbles: true })) })
 try {
  // The script editor has no layer below it: an emptied list is an empty list.
  act(() => root.render(<HTTPReplayPolicyFields section="session" value={{ cache_excluded_mime_types: ['image/png'] }} onChange={onChange} />))
  erase(textarea('Do not cache MIME types'))
  expect(onChange).toHaveBeenLastCalledWith({ cache_excluded_mime_types: [] })
  // An override layer inheriting a list: the explicit empty is its own action.
  act(() => root.render(<HTTPReplayPolicyFields section="session" inherited={{ cache_excluded_mime_types: ['image/png'] }} onChange={onChange} />))
  expect(textarea('Do not cache MIME types').placeholder).toBe('Inherit (image/png)')
  const clear = [...container.querySelectorAll('button')].find(button => button.textContent === 'Override with no value')!
  act(() => clear.dispatchEvent(new MouseEvent('click', { bubbles: true })))
  expect(onChange).toHaveBeenLastCalledWith({ cache_excluded_mime_types: [] })
  // Overridden with no value: the placeholder says so instead of showing the inherited list.
  act(() => root.render(<HTTPReplayPolicyFields section="session" value={{ cache_excluded_mime_types: [] }} inherited={{ cache_excluded_mime_types: ['image/png'] }} onChange={onChange} />))
  expect(textarea('Do not cache MIME types').placeholder).toBe('No entries (overrides inherited)')
 } finally { act(() => root.unmount()); container.remove() }
})

it('drops the decimals of a whole-number policy', () => {
 const container = document.createElement('div'); document.body.appendChild(container)
 const root = createRoot(container); const onChange = vi.fn()
 try {
  act(() => root.render(<HTTPReplayPolicyFields section="timeouts" inherited={{}} onChange={onChange} />))
  const input = [...container.querySelectorAll('label')].find(el => el.textContent?.startsWith('Whole-page timeout'))!.querySelector('input')!
  act(() => { Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, '2500.7'); input.dispatchEvent(new Event('change', { bubbles: true })) })
  expect(onChange).toHaveBeenLastCalledWith({ page_timeout_ms: 2500 })
 } finally { act(() => root.unmount()); container.remove() }
})
