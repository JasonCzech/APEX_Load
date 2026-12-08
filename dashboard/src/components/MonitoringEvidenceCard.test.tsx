// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it, vi } from 'vitest'
import MonitoringEvidenceCard from './MonitoringEvidenceCard'
import { request } from '../hooks/apiClient'
vi.mock('../hooks/apiClient', () => ({ request: vi.fn() }))
it('queries the selected time range and distinguishes no samples from unavailable data', async () => {
 const host=document.createElement('div');document.body.appendChild(host);const root=createRoot(host)
 vi.mocked(request).mockResolvedValue({enabled:true,configured:true,generated_at:new Date().toISOString(),graphs:[]})
 try {
  await act(async()=>root.render(<MonitoringEvidenceCard canManage/>))
  expect(host.textContent).toContain('Configured; no samples returned')
  const range=host.querySelector('select')!
  await act(async()=>{range.value='1440';range.dispatchEvent(new Event('change',{bubbles:true}))})
  const path=vi.mocked(request).mock.calls[1][0]
  const params=new URLSearchParams(path.split('?')[1])
  expect(Date.parse(params.get('end')!)-Date.parse(params.get('start')!)).toBe(24*3600_000)
  vi.mocked(request).mockRejectedValueOnce(new Error('Datasource unreachable'))
  await act(async()=>host.querySelector('button')!.click())
  expect(host.querySelector('[role="alert"]')?.textContent).toContain('Datasource unreachable')
  expect(host.textContent).toContain('Previously loaded samples may be stale')
 }finally{act(()=>root.unmount());host.remove();vi.resetAllMocks()}
})
it('does not ask for deployment-wide graphs a role cannot read', async () => {
 const host=document.createElement('div');document.body.appendChild(host);const root=createRoot(host)
 try {
  await act(async()=>root.render(<MonitoringEvidenceCard canManage={false} access="denied"/>))
  expect(request).not.toHaveBeenCalled()
  expect(host.textContent).toContain('shown to workspace-wide viewers and administrators')
  await act(async()=>root.render(<MonitoringEvidenceCard canManage={false} access="loading"/>))
  expect(request).not.toHaveBeenCalled()
  expect(host.textContent).toContain('Checking datasource')
 }finally{act(()=>root.unmount());host.remove();vi.resetAllMocks()}
})

it('emits access/seriesCount via onSummaryChange and invokes onOpenHelp from the card header button', async () => {
 const host=document.createElement('div');document.body.appendChild(host);const root=createRoot(host)
 const onSummaryChange=vi.fn(); const onOpenHelp=vi.fn()
 vi.mocked(request).mockResolvedValue({enabled:true,configured:true,generated_at:new Date().toISOString(),graphs:[{id:'g1',title:'CPU',unit:'%',series:[{key:'s1',label:'node-1',labels:{},values:[{timestamp:new Date().toISOString(),timestamp_ms:Date.now(),value:42}]}]}]})
 try {
  await act(async()=>root.render(<MonitoringEvidenceCard canManage={false} access="denied" onSummaryChange={onSummaryChange} onOpenHelp={onOpenHelp} />))
  expect(onSummaryChange).toHaveBeenLastCalledWith({ loaded: false, seriesCount: 0, error: '', access: 'denied' })

  await act(async()=>root.render(<MonitoringEvidenceCard canManage={true} access="allowed" highlighted onSummaryChange={onSummaryChange} onOpenHelp={onOpenHelp} />))
  expect(onSummaryChange).toHaveBeenLastCalledWith({ loaded: true, seriesCount: 1, error: '', access: 'allowed' })
  expect(host.querySelector('[data-card-id="target-evidence"]')?.classList.contains('monitor-card-highlighted')).toBe(true)
  expect(host.querySelectorAll('details')).toHaveLength(0)
  expect(host.querySelector('.monitor-evidence-graph-card')?.textContent).toContain('CPU')

  const helpBtn=host.querySelector<HTMLButtonElement>('button[aria-label="Explain Datasource evidence"]')
  await act(async()=>{helpBtn?.click()})
  expect(onOpenHelp).toHaveBeenCalledTimes(1)
 }finally{act(()=>root.unmount());host.remove();vi.resetAllMocks()}
})
