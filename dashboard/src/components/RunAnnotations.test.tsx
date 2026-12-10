// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import RunAnnotations from './RunAnnotations'
import { runAnnotationTimestamp } from './runAnnotationModel'
const request = vi.hoisted(() => vi.fn())
vi.mock('../hooks/apiClient', () => ({ request }))
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
it('lets viewers read retained notes while hiding editor mutation controls', async () => {
 request.mockResolvedValue({revision:2,annotations:[{id:'a',timestamp:'2026-10-01T00:00:00Z',label:'Deployment',created_by:'editor'},{id:'b',timestamp:'2026-10-01T00:00:00Z',label:'Deleted',created_by:'editor',deleted_at:'2026-10-01T00:01:00Z'}]})
 const container=document.createElement('div');document.body.append(container);const root=createRoot(container)
 try {await act(async()=>root.render(<RunAnnotations testId="run" canEdit={false} />));expect(container.textContent).toContain('Deployment');expect(container.textContent).not.toContain('Deleted');expect(container.querySelector('form')).toBeNull();expect(container.textContent).not.toContain('Delete annotation')}
 finally {act(()=>root.unmount());container.remove()}
})

it('preserves execution-commit timestamp precision for a zero-offset annotation', () => {
 const start = '2026-10-01T00:00:00.123456Z'
 expect(runAnnotationTimestamp(start, 0)).toBe(start)
 expect(runAnnotationTimestamp(start, 0.001)).toBe('2026-10-01T00:00:00.124Z')
 expect(() => runAnnotationTimestamp(start, 0.0001)).toThrow()
 expect(() => runAnnotationTimestamp(start, NaN)).toThrow()
})

it('shows run time, reports notes for the timeline, and confirms before deleting', async () => {
 const confirmAction = await import('./ux/confirmAction')
 const confirm = vi.spyOn(confirmAction, 'confirmAction').mockResolvedValue(false)
 request.mockReset()
 request.mockResolvedValue({revision:2,annotations:[{id:'a',timestamp:'2026-10-01T00:00:15Z',label:'Deployment',created_by:'editor'}]})
 const onChange = vi.fn()
 const container=document.createElement('div');document.body.append(container);const root=createRoot(container)
 try {
  await act(async()=>root.render(<RunAnnotations testId="run" canEdit startedAt="2026-10-01T00:00:00Z" onAnnotationsChange={onChange} />))
  expect(container.textContent).toContain('at 0:15 (')
  expect(onChange).toHaveBeenLastCalledWith([{ id: 'a', label: 'Deployment', timestamp: '2026-10-01T00:00:15Z' }])
  const remove = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Delete annotation Deployment')!
  await act(async()=>remove.click())
  expect(confirm).toHaveBeenCalledWith(expect.stringContaining('Deployment'), expect.objectContaining({ destructive: true }))
  // Declined: nothing is deleted.
  expect(request).toHaveBeenCalledTimes(1)
 } finally {act(()=>root.unmount());container.remove();confirm.mockRestore()}
})

it('starts collapsed when empty if defaultCollapsedWhenEmpty is set and opens once notes exist', async () => {
 request.mockReset()
 request.mockResolvedValue({revision:1,annotations:[]})
 const container=document.createElement('div');document.body.append(container);const root=createRoot(container)
 try {
  await act(async()=>root.render(<RunAnnotations testId="run-empty" canEdit defaultCollapsedWhenEmpty />))
  const details = container.querySelector<HTMLDetailsElement>('details.run-report-disclosure')
  expect(details).toBeTruthy()
  expect(details?.open).toBe(false)
  expect(container.textContent).toContain('0 notes')

  request.mockResolvedValue({revision:2,annotations:[{id:'n1',timestamp:'2026-10-01T00:00:05Z',label:'Note',created_by:'editor'}]})
  await act(async()=>root.render(<RunAnnotations testId="run-empty" canEdit defaultCollapsedWhenEmpty reloadKey={1} />))
  expect(details?.open).toBe(true)
  expect(container.textContent).toContain('1 note')

  // Closing the disclosure stays closed across parent re-renders unless reloadKey increments again.
  await act(async()=>{ details!.open = false; details!.dispatchEvent(new Event('toggle')) })
  await act(async()=>root.render(<RunAnnotations testId="run-empty" canEdit={false} defaultCollapsedWhenEmpty reloadKey={1} />))
  expect(details?.open).toBe(false)
 } finally {act(()=>root.unmount());container.remove()}
})

it('opens with Load failed pill when initial annotation fetch fails', async () => {
 request.mockReset()
 request.mockRejectedValue(new Error('network down'))
 const container=document.createElement('div');document.body.append(container);const root=createRoot(container)
 try {
  await act(async()=>root.render(<RunAnnotations testId="run-err" canEdit defaultCollapsedWhenEmpty />))
  const details = container.querySelector<HTMLDetailsElement>('details.run-report-disclosure')
  expect(details?.open).toBe(true)
  expect(container.textContent).toContain('Load failed')
  expect(container.querySelector('[role="alert"]')?.textContent).toContain('network down')
 } finally {act(()=>root.unmount());container.remove()}
})

it('does not leak annotations or open state when testId changes without a key', async () => {
 request.mockReset()
 request.mockImplementation(async (path: string) => (
  path.includes('run-with-notes')
   ? { revision: 1, annotations: [{ id: 'a1', timestamp: '2026-10-01T00:00:05Z', label: 'Note', created_by: 'editor' }] }
   : { revision: 1, annotations: [] }
 ))
 const container = document.createElement('div'); document.body.append(container); const root = createRoot(container)
 try {
  await act(async () => root.render(<RunAnnotations testId="run-with-notes" canEdit defaultCollapsedWhenEmpty />))
  const details = container.querySelector<HTMLDetailsElement>('details.run-report-disclosure')
  expect(details?.open).toBe(true)
  await act(async () => root.render(<RunAnnotations testId="run-no-notes" canEdit defaultCollapsedWhenEmpty />))
  expect(details?.open).toBe(false)
  expect(container.textContent).toContain('0 notes')
 } finally { act(() => root.unmount()); container.remove() }
})

it('ignores in-flight annotation mutations after unkeyed testId switch', async () => {
 let resolvePost: ((value: unknown) => void) | undefined
 request.mockReset()
 request.mockImplementation((path: string, opts?: { method?: string }) => {
  if (opts?.method === 'POST') return new Promise(resolve => { resolvePost = resolve })
  return Promise.resolve({ revision: 1, annotations: [{ id: 'a1', timestamp: '2026-10-01T00:00:05Z', label: 'Note', created_by: 'editor' }] })
 })
 const container = document.createElement('div'); document.body.append(container); const root = createRoot(container)
 try {
  await act(async () => root.render(<RunAnnotations testId="run-a" startedAt="2026-10-01T00:00:00Z" canEdit />))
  const labelInput = container.querySelector<HTMLInputElement>('input[maxLength="256"]')!
  await act(async () => {
   Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(labelInput, 'Pending')
   labelInput.dispatchEvent(new Event('input', { bubbles: true }))
  })
  await act(async () => { container.querySelector('form')?.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })) })
  await act(async () => root.render(<RunAnnotations testId="run-b" startedAt="2026-10-01T00:00:00Z" canEdit />))
  await act(async () => root.render(<RunAnnotations testId="run-a" startedAt="2026-10-01T00:00:00Z" canEdit />))
  await act(async () => {
   const refreshedLabel = container.querySelector<HTMLInputElement>('input[maxLength="256"]')!
   Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(refreshedLabel, 'KeepDraft')
   refreshedLabel.dispatchEvent(new Event('input', { bubbles: true }))
  })
  await act(async () => resolvePost?.({ revision: 2, annotations: [] }))
  expect(container.querySelector<HTMLButtonElement>('button')?.disabled).toBe(false)
  expect(container.querySelector<HTMLInputElement>('input[maxLength="256"]')?.value).toBe('KeepDraft')
  expect(container.textContent).toContain('Note')
 } finally { act(() => root.unmount()); container.remove() }
})
