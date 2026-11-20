// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { SortHeader } from './SortHeader'

describe('SortHeader', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })

  it('renders scope="col", sets aria-sort only on the active column, and triggers onSort', async () => {
    const onSort = vi.fn()
    await act(async () => {
      root.render(
        <table>
          <thead>
            <tr>
              <SortHeader label="User" field="user" sort={{ field: 'user', direction: 'asc' }} onSort={onSort} />
              <SortHeader label="Usage" field="usage" sort={{ field: 'user', direction: 'asc' }} onSort={onSort} numeric />
            </tr>
          </thead>
        </table>,
      )
    })

    const headers = Array.from(container.querySelectorAll('th'))
    expect(headers).toHaveLength(2)
    expect(headers[0].getAttribute('scope')).toBe('col')
    expect(headers[0].getAttribute('aria-sort')).toBe('ascending')
    expect(headers[1].getAttribute('scope')).toBe('col')
    expect(headers[1].hasAttribute('aria-sort')).toBe(false)
    expect(headers[1].classList.contains('num')).toBe(true)

    await act(async () => {
      root.render(
        <table>
          <thead>
            <tr>
              <SortHeader label="User" field="user" sort={{ field: 'usage', direction: 'desc' }} onSort={onSort} />
              <SortHeader label="Usage" field="usage" sort={{ field: 'usage', direction: 'desc' }} onSort={onSort} numeric />
            </tr>
          </thead>
        </table>,
      )
    })

    expect(headers[0].hasAttribute('aria-sort')).toBe(false)
    expect(headers[1].getAttribute('aria-sort')).toBe('descending')

    await act(async () => {
      headers[0].querySelector('button')?.click()
    })
    expect(onSort).toHaveBeenCalledWith('user')
  })
})
