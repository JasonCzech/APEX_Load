// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { expect, it } from 'vitest'
import MonitorEvidenceTable from './MonitorEvidenceTable'
;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

it('renders MonitorEvidenceTable inside an accessible horizontal scroll region with column scopes', () => {
  const container = document.createElement('div'); const root = createRoot(container)
  act(() => root.render(<MonitorEvidenceTable provider="Dynatrace" evidence={[{ id: 'ev-1', provider: 'dynatrace', source_id: 'dt-1', kind: 'problem', severity: 'error', summary: 'High CPU', timestamp_utc: '2026-10-05T00:00:00Z' }]} />))
  const wrap = container.querySelector<HTMLElement>('.advanced-group-table-wrap[role="region"]')
  expect(wrap?.getAttribute('tabindex')).toBe('0')
  expect(wrap?.getAttribute('aria-label')).toBe('Retained Dynatrace evidence')
  expect(wrap?.querySelector('caption.sr-only')?.textContent).toBe('Retained Dynatrace evidence')
  const ths = Array.from(wrap?.querySelectorAll('thead th') ?? [])
  expect(ths).toHaveLength(7)
  expect(ths.every(th => th.getAttribute('scope') === 'col')).toBe(true)
  act(() => root.unmount())
})
