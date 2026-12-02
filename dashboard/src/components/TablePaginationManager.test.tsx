// @vitest-environment jsdom

import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import TablePaginationManager from './TablePaginationManager'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

function buildTable(
  rowCount: number,
  options: { wrapperClass?: string; siblingHeading?: boolean; tableClass?: string } = {},
) {
  const host = document.createElement('div')
  if (options.wrapperClass) host.className = options.wrapperClass
  if (options.siblingHeading) {
    const heading = document.createElement('h3')
    heading.textContent = 'Sibling'
    host.appendChild(heading)
  }
  const table = document.createElement('table')
  if (options.tableClass) table.className = options.tableClass
  const tbody = document.createElement('tbody')
  for (let index = 0; index < rowCount; index += 1) {
    const row = document.createElement('tr')
    const cell = document.createElement('td')
    cell.textContent = `Row ${index + 1}`
    row.appendChild(cell)
    tbody.appendChild(row)
  }
  table.appendChild(tbody)
  host.appendChild(table)
  document.body.appendChild(host)
  return { host, table }
}

async function flushTableScan() {
  await act(async () => {
    await new Promise(resolve => window.setTimeout(resolve, 10))
  })
}

async function flushObservedScan() {
  await act(async () => {
    await new Promise(resolve => window.setTimeout(resolve, 60))
  })
}

describe('TablePaginationManager', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    localStorage.clear()
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    document.body.innerHTML = ''
    document.documentElement.style.removeProperty('--table-viewport-max-height')
    delete document.documentElement.dataset.tableRows
    localStorage.clear()
  })

  it('leaves every row visible without injecting pagination toolbars', async () => {
    const { table } = buildTable(40, { wrapperClass: 'data-table' })

    act(() => {
      root.render(<TablePaginationManager />)
    })
    await flushTableScan()

    const rows = Array.from(table.tBodies[0].rows)
    expect(rows).toHaveLength(40)
    expect(rows.every(row => !row.hidden)).toBe(true)
    expect(document.querySelector('.table-pagination-toolbar')).toBeNull()
  })

  it('syncs --table-viewport-max-height from personal tableRows preference', async () => {
    localStorage.setItem('apexload.personal-preferences', JSON.stringify({ tableRows: 25 }))
    act(() => {
      root.render(<TablePaginationManager />)
    })
    await flushTableScan()

    expect(document.documentElement.dataset.tableRows).toBe('25')
    expect(document.documentElement.style.getPropertyValue('--table-viewport-max-height')).toBe('760px')

    act(() => {
      root.unmount()
    })
    expect(document.documentElement.style.getPropertyValue('--table-viewport-max-height')).toBe('')
    root = createRoot(container)
  })

  it('marks unstyled single-child div wrappers for fixed viewport scrolling without reparenting', async () => {
    const { host: plainHost, table } = buildTable(15)
    const { host: styledHost } = buildTable(15, { wrapperClass: 'run-report-table-wrap' })
    const { host: multiChildHost } = buildTable(15, { siblingHeading: true })

    act(() => {
      root.render(<TablePaginationManager />)
    })
    await flushTableScan()

    expect(plainHost.dataset.tableViewport).toBe('managed')
    expect(table.parentElement).toBe(plainHost)
    expect(styledHost.dataset.tableViewport).toBeUndefined()
    expect(multiChildHost.dataset.tableViewport).toBeUndefined()

    act(() => {
      plainHost.remove()
    })
    await flushObservedScan()
    expect(plainHost.dataset.tableViewport).toBeUndefined()
  })
})
