// @vitest-environment jsdom
import { StrictMode, act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import DataRowGrid, { type DataGridRow } from './DataRowGrid'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

async function type(input: HTMLInputElement, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

async function key(input: HTMLInputElement, name: string) {
  await act(async () => { input.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true })) })
}

function mockVirtualViewport(rowCount = 120) {
  const offsetWidthDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetWidth')
  const offsetHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight')
  const clientHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientHeight')
  const scrollHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollHeight')
  const scrollToDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollTo')
  const scrollToSpy = vi.fn(function (this: HTMLElement, options?: ScrollToOptions | number, y?: number) {
    const top = typeof options === 'number' ? (y ?? 0) : (options?.top ?? 0)
    this.scrollTop = top
    this.dispatchEvent(new Event('scroll'))
  })
  Object.defineProperty(HTMLElement.prototype, 'offsetWidth', { value: 800, configurable: true })
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { value: 440, configurable: true })
  Object.defineProperty(HTMLElement.prototype, 'clientHeight', { value: 440, configurable: true })
  Object.defineProperty(HTMLElement.prototype, 'scrollHeight', { value: rowCount * 34, configurable: true })
  Object.defineProperty(HTMLElement.prototype, 'scrollTo', { value: scrollToSpy, configurable: true })
  return {
    scrollToSpy,
    restore() {
      const restore = (prop: string, desc: PropertyDescriptor | undefined) => {
        if (desc) Object.defineProperty(HTMLElement.prototype, prop, desc)
        else delete (HTMLElement.prototype as unknown as Record<string, unknown>)[prop]
      }
      restore('offsetWidth', offsetWidthDesc)
      restore('offsetHeight', offsetHeightDesc)
      restore('clientHeight', clientHeightDesc)
      restore('scrollHeight', scrollHeightDesc)
      restore('scrollTo', scrollToDesc)
    },
  }
}

describe('DataRowGrid', () => {
  let container: HTMLDivElement
  let root: Root
  const rows: DataGridRow[] = [
    { id: 'r1', values: { id: 'C-1', email: '' } },
    { id: 'r2', values: { id: 'C-2' }, status: 'consumed', details: 'version 2' },
  ]
  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })
  afterEach(async () => {
    await act(async () => root.unmount())
    container.remove()
  })
  const cell = (label: string) => container.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`)!

  it('shows absent and empty cells apart when read-only', async () => {
    await act(async () => root.render(<DataRowGrid label="Preview" columns={['id', 'email']} rows={rows} />))
    const table = container.querySelector('table[aria-label="Preview"]')!
    expect(Array.from(table.querySelectorAll('thead th')).map(th => th.textContent)).toEqual(['Row#', 'id', 'email'])
    const [first, second] = Array.from(table.querySelectorAll('tbody tr'))
    expect(first.querySelectorAll('td')[1].textContent).toBe('Empty')
    expect(second.querySelectorAll('td')[1].textContent).toBe('—Not set')
    expect(second.textContent).toContain('consumed')
    expect(container.querySelector('input')?.type).toBe('checkbox')
    expect(table.textContent).not.toContain('version 2')
    await act(async () => { container.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click() })
    expect(table.textContent).toContain('version 2')
  })

  it('saves a changed cell once, keeps a failed value, and reverts on Escape', async () => {
    const commit = vi.fn().mockResolvedValueOnce(false).mockResolvedValueOnce(true)
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email']} rows={rows} onCellCommit={commit} />))
    // Leaving an untouched or unchanged cell sends nothing.
    await act(async () => { cell('email, row 2').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    await type(cell('id, row 1'), 'C-1')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(commit).not.toHaveBeenCalled()

    await type(cell('id, row 1'), 'C-9')
    await key(cell('id, row 1'), 'Enter')
    expect(commit).toHaveBeenCalledWith(rows[0], 'id', 'C-9')
    expect(cell('id, row 1').value).toBe('C-9')
    expect(cell('id, row 1').getAttribute('aria-invalid')).toBe('true')
    await key(cell('id, row 1'), 'Escape')
    expect(cell('id, row 1').value).toBe('C-1')
    expect(cell('id, row 1').getAttribute('aria-invalid')).toBeNull()

    await type(cell('email, row 2'), 'b@example.test')
    await act(async () => { cell('email, row 2').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(commit).toHaveBeenLastCalledWith(rows[1], 'email', 'b@example.test')
    expect(cell('email, row 2').getAttribute('aria-invalid')).toBeNull()
  })

  it('adds a typed row on Enter and refuses a paste that would drop values', async () => {
    const add = vi.fn().mockResolvedValue(true)
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email']} rows={rows} onAddRows={add} />))
    await type(cell('email, new row'), 'n@example.test')
    await key(cell('email, new row'), 'Enter')
    expect(add).toHaveBeenCalledWith([{ email: 'n@example.test' }])
    expect(cell('email, new row').value).toBe('')

    const paste = (text: string) => {
      const event = new Event('paste', { bubbles: true, cancelable: true }) as Event & { clipboardData: { getData: () => string } }
      event.clipboardData = { getData: () => text }
      return event
    }
    await act(async () => { cell('email, new row').dispatchEvent(paste('a@x\tb@y\n')) })
    expect(add).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('Nothing was pasted: 1 value(s) fall past the last column.')
    await act(async () => { cell('id, new row').dispatchEvent(paste('C-7\ta@x\nC-8\tb@y\n')) })
    expect(add).toHaveBeenLastCalledWith([{ id: 'C-7', email: 'a@x' }, { id: 'C-8', email: 'b@y' }])
  })

  it('preserves explicit empty values without filling untouched columns', async () => {
    const commit = vi.fn().mockResolvedValue(true)
    const add = vi.fn().mockResolvedValue(true)
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email', 'region']} rows={rows} onCellCommit={commit} onAddRows={add} markEmpty />))
    await type(cell('email, row 2'), 'temporary')
    await type(cell('email, row 2'), '')
    await key(cell('email, row 2'), 'Enter')
    expect(commit).toHaveBeenLastCalledWith(rows[1], 'email', '')

    await act(async () => { const empty = container.querySelector<HTMLButtonElement>('button[aria-label="Set region empty, row 1"]')!; empty.focus(); empty.click() })
    expect(document.activeElement).toBe(cell('region, row 1'))
    expect(commit).toHaveBeenLastCalledWith(rows[0], 'region', '')

    await type(cell('id, new row'), 'C-3')
    await type(cell('email, new row'), 'temporary')
    await type(cell('email, new row'), '')
    await key(cell('id, new row'), 'Enter')
    expect(add).toHaveBeenLastCalledWith([{ id: 'C-3', email: '' }])

    await act(async () => { const empty = container.querySelector<HTMLButtonElement>('button[aria-label="Set email empty, new row"]')!; empty.focus(); empty.click() })
    expect(document.activeElement).toBe(cell('email, new row'))
    await key(cell('email, new row'), 'Enter')
    expect(add).toHaveBeenLastCalledWith([{ email: '' }])
    expect(add).toHaveBeenCalledTimes(2)
  })

  it('checks a new column name before adding it', async () => {
    const addColumn = vi.fn().mockResolvedValue(true)
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id']} rows={[]} onAddColumn={addColumn} maxColumns={2} />))
    const open = Array.from(container.querySelectorAll('button')).find(button => button.textContent === 'Add column')!
    await act(async () => open.click())
    const name = container.querySelector<HTMLInputElement>('.data-grid-add-column input')!
    await type(name, 'id')
    await act(async () => container.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })))
    expect(container.querySelector('[role="alert"]')?.textContent).toBe('There is already a column named "id".')
    expect(addColumn).not.toHaveBeenCalled()
    await type(name, ' region ')
    await act(async () => container.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true })))
    expect(addColumn).toHaveBeenCalledWith('region')
    expect(container.querySelector('.data-grid-add-column')).toBeNull()
  })

  it('saves a cell edited again while its first save was still running', async () => {
    let finishFirst!: (saved: boolean) => void
    const commit = vi.fn().mockImplementationOnce(() => new Promise<boolean>(resolve => { finishFirst = resolve })).mockResolvedValue(true)
    const view = (current: DataGridRow[]) => <DataRowGrid label="Rows" columns={['id', 'email']} rows={current} onCellCommit={commit} />
    await act(async () => root.render(view(rows)))
    await type(cell('id, row 1'), 'C-8')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    await type(cell('id, row 1'), 'C-9')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(commit).toHaveBeenCalledTimes(1)
    const saved = [{ ...rows[0], values: { ...rows[0].values, id: 'C-8' } }, rows[1]]
    await act(async () => { root.render(view(saved)); finishFirst(true) })
    expect(commit).toHaveBeenCalledTimes(2)
    expect(commit.mock.lastCall?.slice(1)).toEqual(['id', 'C-9'])
    expect(container.textContent).toContain('Saved id in row 1.')
  })

  it('describes a failed cell and refuses a block pasted into one cell', async () => {
    const commit = vi.fn().mockResolvedValue(false)
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email']} rows={rows} onCellCommit={commit} onAddRows={vi.fn()} />))
    await type(cell('id, row 1'), 'C-9')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    const description = document.getElementById(cell('id, row 1').getAttribute('aria-describedby') || '')
    expect(description?.textContent).toBe('id in row 1 was not saved. Press Enter in the cell to try again, or Escape to undo the change.')
    await key(cell('id, row 1'), 'Escape')
    expect(cell('id, row 1').getAttribute('aria-describedby')).toBeNull()
    const paste = new Event('paste', { bubbles: true, cancelable: true }) as Event & { clipboardData: { getData: () => string } }
    paste.clipboardData = { getData: () => 'C-1\ta@x' }
    await act(async () => { cell('email, row 2').dispatchEvent(paste) })
    expect(paste.defaultPrevented).toBe(true)
    expect(container.textContent).toContain('To add rows, paste them into the last line')
  })

  it('keeps cells usable while a row is being added and names live-table gaps', async () => {
    let finish!: (ok: boolean) => void
    const add = vi.fn(() => new Promise<boolean>(resolve => { finish = resolve }))
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email']} rows={rows} onAddRows={add} markEmpty />))
    await type(cell('id, new row'), 'C-3')
    await key(cell('id, new row'), 'Enter')
    expect(cell('id, new row').disabled).toBe(false)
    expect([...container.querySelectorAll('button')].find(button => button.textContent === 'Add row')?.disabled).toBe(true)
    await act(async () => finish(true))
    expect(cell('id, new row').value).toBe('')
    expect([...container.querySelectorAll('.data-grid-empty-value')].map(node => node.textContent)).toEqual(['empty', 'absent'])
  })

  it('saves once when Enter moves focus away from the edited cell', async () => {
    const commit = vi.fn().mockResolvedValue(true)
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email']} rows={rows} onCellCommit={commit} />))
    const edited = cell('id, row 1')
    await act(async () => edited.focus())
    await type(edited, 'C-9')
    await key(edited, 'Enter')
    await act(async () => { edited.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    await act(async () => Promise.resolve())
    expect(commit).toHaveBeenCalledTimes(1)
  })

  it('tracks live drafts, restores rejected commits, and flushes unblurred drafts on unmount only when tracking drafts', async () => {
    const syncCommit = vi.fn()
    const onDraft = vi.fn()
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id', 'email']}
        rows={[{ id: 'r1', values: { id: 'alice', email: 'a@example.test' } }]}
        onCellCommit={syncCommit}
        onCellDraftChange={onDraft}
      />,
    ))
    const idInput = cell('id, row 1')
    await type(idInput, 'al')
    await type(idInput, 'alice-draft')
    expect(syncCommit).not.toHaveBeenCalled()
    expect(onDraft).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'r1' }), 'id', 'alice-draft')

    await key(idInput, 'Escape')
    expect(idInput.value).toBe('alice')
    expect(onDraft).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'r1' }), 'id', null)

    // A commit that leaves rows unchanged drops its draft cleanly once settled.
    await type(idInput, 'bad-name')
    await key(idInput, 'Enter')
    expect(syncCommit).toHaveBeenCalledWith(expect.objectContaining({ id: 'r1' }), 'id', 'bad-name')
    expect(idInput.value).toBe('alice')

    await type(idInput, 'alice-unmounted')
    await act(async () => root.unmount())
    expect(syncCommit).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'r1' }), 'id', 'alice-unmounted')

    // Re-create root cleanly for afterEach and check default unmount without onCellDraftChange.
    root = createRoot(container)
    const passiveCommit = vi.fn()
    await act(async () => root.render(
      <DataRowGrid label="Rows" columns={['id']} rows={[{ id: 'r1', values: { id: 'alice' } }]} onCellCommit={passiveCommit} />,
    ))
    await type(cell('id, row 1'), 'alice-ignored')
    await act(async () => root.unmount())
    expect(passiveCommit).not.toHaveBeenCalled()
    root = createRoot(container)
  })

  it('virtualizes large tables, flushes scrolled-out unfailed drafts, and honors scrollRequest', async () => {
    const viewport = mockVirtualViewport()
    try {
      const manyRows: DataGridRow[] = Array.from({ length: 120 }, (_, i) => ({
        id: `r-${i}`,
        values: { name: `user-${i}` },
      }))
      const commit = vi.fn().mockImplementation(async (row: DataGridRow) => row.id !== 'r-1')
      const scrollIntoView = vi.fn()
      Element.prototype.scrollIntoView = scrollIntoView

      // Below virtualizeAbove threshold -> no data-table-pagination opt-out.
      await act(async () => root.render(
        <DataRowGrid
          label="Small rows"
          columns={['name']}
          rows={manyRows.slice(0, 3)}
          virtualizeAbove={50}
        />,
      ))
      expect(container.querySelector('table[aria-label="Small rows"]')?.getAttribute('data-table-pagination')).toBeNull()

      const renderGrid = (scrollRequest?: { row: number; token: number } | null) => (
        <DataRowGrid
          label="Large rows"
          columns={['name']}
          rows={manyRows}
          searchable
          virtualizeAbove={50}
          scrollRequest={scrollRequest}
          onCellCommit={commit}
        />
      )
      await act(async () => root.render(renderGrid()))
      const table = container.querySelector('table[aria-label="Large rows"]')!
      expect(table.getAttribute('data-table-pagination')).toBe('off')
      expect(table.getAttribute('aria-rowcount')).toBe('121')
      const mountedRows = container.querySelectorAll('tbody tr[data-grid-row]')
      expect(mountedRows.length).toBeGreaterThan(0)
      expect(mountedRows.length).toBeLessThan(60)
      expect(mountedRows[0].getAttribute('aria-rowindex')).toBe('2')

      // Dirty row 0 (will succeed on flush) and row 1 (fails and stays failed).
      await type(cell('name, row 1'), 'edited-0')
      await type(cell('name, row 2'), 'bad-1')
      await key(cell('name, row 2'), 'Enter')
      expect(commit).toHaveBeenCalledWith(manyRows[1], 'name', 'bad-1')
      expect(commit).toHaveBeenCalledTimes(1)

      const scrollEl = container.querySelector('.data-grid-scroll') as HTMLDivElement
      scrollEl.scrollTop = 2040
      await act(async () => {
        scrollEl.dispatchEvent(new Event('scroll'))
      })

      // Both top and bottom spacer rows appear while windowed in the middle, and row header numbers reflect real indices.
      expect(container.querySelectorAll('tbody tr.data-grid-spacer')).toHaveLength(2)
      const firstWindowedHeader = container.querySelector('tbody tr[data-grid-row] th.data-grid-number')?.textContent
      expect(Number(firstWindowedHeader)).toBeGreaterThan(20)

      // Row 0 scrolled out -> flushed once; row 1 was failed -> not retried silently.
      expect(commit).toHaveBeenCalledTimes(2)
      expect(commit).toHaveBeenLastCalledWith(manyRows[0], 'name', 'edited-0')

      // Scrolling back via scrollRequest mounts row 0 again, and out-of-bounds targets clamp.
      await act(async () => root.render(renderGrid({ row: 999, token: 1 })))
      expect(container.querySelector(`tbody tr[data-grid-row="${manyRows.length - 1}"]`)).not.toBeNull()

      const scrollCallsAfterToken1 = viewport.scrollToSpy.mock.calls.length
      await act(async () => root.render(renderGrid({ row: 999, token: 1 })))
      expect(viewport.scrollToSpy).toHaveBeenCalledTimes(scrollCallsAfterToken1)

      await act(async () => root.render(renderGrid({ row: -5, token: 2 })))
      expect(container.querySelector('tbody tr[data-grid-row="0"]')).not.toBeNull()

      // Hidden target under an active search announces instead of scrolling to an unrelated match.
      const search = container.querySelector<HTMLInputElement>('input[aria-label="Search rows"]')!
      await type(search, 'user-0')
      const scrollCallsBeforeHidden = viewport.scrollToSpy.mock.calls.length
      await act(async () => root.render(renderGrid({ row: 79, token: 3 })))
      expect(viewport.scrollToSpy).toHaveBeenCalledTimes(scrollCallsBeforeHidden)
      expect(container.querySelector('.sr-only[aria-live="polite"]')?.textContent).toContain('Row 80 is hidden by the current search.')
    } finally {
      viewport.restore()
    }
  })

  it('flushes unfailed cell drafts when search filters out the edited row', async () => {
    const viewport = mockVirtualViewport(65)
    try {
      const commit = vi.fn().mockResolvedValue(true)
      const manyRows: DataGridRow[] = Array.from({ length: 65 }, (_, i) => ({
        id: `r${i + 1}`,
        values: { name: i === 0 ? 'alpha-unique' : `item-${i + 1}` },
      }))
      await act(async () => root.render(
        <DataRowGrid
          label="Search flush"
          columns={['name']}
          rows={manyRows}
          searchable
          virtualizeAbove={50}
          onCellCommit={commit}
        />,
      ))
      await type(cell('name, row 1'), 'alpha-edited')
      expect(commit).not.toHaveBeenCalled()

      const search = container.querySelector<HTMLInputElement>('input[aria-label="Search rows"]')!
      await type(search, 'zzz-none')
      expect(commit).toHaveBeenCalledTimes(1)
      expect(commit).toHaveBeenCalledWith(manyRows[0], 'name', 'alpha-edited')
    } finally {
      viewport.restore()
    }
  })

  it('controlled sort reports clicks and does not reorder rows', async () => {
    const onSortChange = vi.fn()
    const viewRows: DataGridRow[] = [
      { id: 'r1', values: { name: 'bob' } },
      { id: 'r2', values: { name: 'alice' } },
    ]
    await act(async () => root.render(<DataRowGrid label="Server sorted" columns={['name']} rows={viewRows} sort={null} onSortChange={onSortChange} />))
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Sort name ascending"]')!.click())
    expect(onSortChange).toHaveBeenLastCalledWith({ column: 'name', direction: 'asc' })
    expect(Array.from(container.querySelectorAll('tbody tr')).map(tr => tr.querySelectorAll('td')[0].textContent)).toEqual(['bob', 'alice'])
    expect(container.querySelector('th[aria-sort="none"]')).not.toBeNull()
  })

  it('controlled sort sets aria-sort from props and cycles to none', async () => {
    const onSortChange = vi.fn()
    const viewRows: DataGridRow[] = [{ id: 'r1', values: { name: 'bob' } }]
    await act(async () => root.render(<DataRowGrid label="Server sorted" columns={['name']} rows={viewRows} sort={{ column: 'name', direction: 'desc' }} onSortChange={onSortChange} />))
    expect(container.querySelector('th[aria-sort="descending"]')).not.toBeNull()
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Clear sort on name"]')!.click())
    expect(onSortChange).toHaveBeenLastCalledWith(null)
  })

  it('filters and sorts rows locally and supports clearing no-match filters', async () => {
    const viewRows: DataGridRow[] = [
      { id: 'r1', values: { name: 'bob', score: '10' } },
      { id: 'r2', values: { name: 'alice', score: '2' } },
      { id: 'r3', values: { name: 'carol', score: '' } },
    ]
    await act(async () => root.render(
      <DataRowGrid
        label="Searchable"
        columns={['name', 'score']}
        rows={viewRows}
        searchable
        sortable
        labels={{ search: 'Find user', filterColumn: 'User column' }}
      />,
    ))
    const sortAsc = container.querySelector<HTMLButtonElement>('button[aria-label="Sort name ascending"]')!
    await act(async () => sortAsc.click())
    expect(container.querySelector('th[aria-sort="ascending"]')).not.toBeNull()
    expect(Array.from(container.querySelectorAll('tbody tr')).map(tr => tr.querySelectorAll('td')[0].textContent)).toEqual(['alice', 'bob', 'carol'])

    const sortDesc = container.querySelector<HTMLButtonElement>('button[aria-label="Sort name descending"]')!
    await act(async () => sortDesc.click())
    expect(container.querySelector('th[aria-sort="descending"]')).not.toBeNull()
    expect(Array.from(container.querySelectorAll('tbody tr')).map(tr => tr.querySelectorAll('td')[0].textContent)).toEqual(['carol', 'bob', 'alice'])

    const clearSort = container.querySelector<HTMLButtonElement>('button[aria-label="Clear sort on name"]')!
    await act(async () => clearSort.click())
    expect(Array.from(container.querySelectorAll('tbody tr')).map(tr => tr.querySelectorAll('td')[0].textContent)).toEqual(['bob', 'alice', 'carol'])

    const search = container.querySelector<HTMLInputElement>('input[aria-label="Find user"]')!
    const colSelect = container.querySelector<HTMLSelectElement>('select[aria-label="User column"]')!
    await type(search, 'bob')
    expect(container.textContent).toContain('1/3 rows')
    expect(container.querySelectorAll('tbody tr')).toHaveLength(1)
    expect(container.querySelector('tbody .data-grid-number')?.textContent).toBe('1')

    await act(async () => {
      colSelect.value = 'score'
      colSelect.dispatchEvent(new Event('change', { bubbles: true }))
    })
    expect(container.querySelector('.data-grid-no-match .ux-empty-title')?.textContent).toBe('No rows match the search.')
    const clearBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Clear search')!
    await act(async () => clearBtn.click())
    expect(container.querySelectorAll('tbody tr')).toHaveLength(3)
  })

  it('refocuses the new row input using the filtered view position after adding a row while searching', async () => {
    let currentRows: DataGridRow[] = [
      { id: 'r1', values: { name: 'bob' } },
      { id: 'r2', values: { name: 'alice' } },
      { id: 'r3', values: { name: 'carol' } },
    ]
    const renderGrid = () => root.render(
      <DataRowGrid
        label="Filtered add"
        columns={['name']}
        rows={currentRows}
        searchable
        onAddRows={async added => {
          currentRows = [...currentRows, ...added.map((values, i) => ({ id: `r-new-${i}`, values }))]
          await act(async () => { renderGrid() })
          return true
        }}
      />,
    )
    await act(async () => { renderGrid() })
    const search = container.querySelector<HTMLInputElement>('input[aria-label="Search rows"]')!
    await type(search, 'bob')
    const newRowInput = cell('name, new row')
    await type(newRowInput, 'bobby')
    const addBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Add row')!
    addBtn.focus()
    await act(async () => addBtn.click())
    expect(document.activeElement).toBe(cell('name, new row'))
  })

  it('pastes cell ranges, blocks while searching/sorting, and clears drafts on success', async () => {
    const onPaste = vi.fn().mockResolvedValueOnce(false).mockResolvedValueOnce(true)
    const sample: DataGridRow[] = [
      { id: 'r1', values: { a: '1', b: '2' } },
      { id: 'r2', values: { a: '3', b: '4' } },
    ]
    await act(async () => root.render(
      <DataRowGrid
        label="Paste grid"
        columns={['a', 'b']}
        rows={sample}
        searchable
        onCellCommit={vi.fn()}
        onPasteCells={onPaste}
        parsePaste={text => text.trim().split('\n').map(line => line.split(','))}
      />,
    ))
    const makePaste = (text: string) => {
      const event = new Event('paste', { bubbles: true, cancelable: true }) as Event & { clipboardData: { getData: () => string } }
      event.clipboardData = { getData: () => text }
      return event
    }

    // Search active blocks paste with notice.
    await type(container.querySelector<HTMLInputElement>('input[aria-label="Search rows"]')!, '1')
    await act(async () => { cell('a, row 1').dispatchEvent(makePaste('9,8\n7,6')) })
    expect(onPaste).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Clear the search, column filters, and column sort before pasting a block of cells.')
    await type(container.querySelector<HTMLInputElement>('input[aria-label="Search rows"]')!, '')

    // Overflow blocks paste.
    await act(async () => { cell('b, row 1').dispatchEvent(makePaste('9,8\n7,6')) })
    expect(onPaste).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Nothing was pasted: 2 value(s) fall past the last column.')

    // Stage local draft on r1/a, reject first paste -> draft stays.
    await type(cell('a, row 1'), 'local')
    await act(async () => { cell('a, row 1').dispatchEvent(makePaste('x,y\nz,w\nm,n')) })
    expect(onPaste).toHaveBeenCalledTimes(1)
    expect(onPaste).toHaveBeenCalledWith({
      changes: [
        { row: sample[0], rowIndex: 0, column: 'a', columnIndex: 0, value: 'x' },
        { row: sample[0], rowIndex: 0, column: 'b', columnIndex: 1, value: 'y' },
        { row: sample[1], rowIndex: 1, column: 'a', columnIndex: 0, value: 'z' },
        { row: sample[1], rowIndex: 1, column: 'b', columnIndex: 1, value: 'w' },
      ],
      added: [{ a: 'm', b: 'n' }],
    })
    expect(cell('a, row 1').value).toBe('local')

    // Accepted second paste clears draft and announces count.
    await act(async () => { cell('a, row 1').dispatchEvent(makePaste('x,y\nz,w')) })
    expect(cell('a, row 1').value).toBe('1')
    expect(container.textContent).toContain('Pasted 4 cells.')

    // Default tab-separated parser works when parsePaste is omitted.
    const defaultOnPaste = vi.fn().mockResolvedValue(true)
    await act(async () => root.render(
      <DataRowGrid
        label="Default paste"
        columns={['a', 'b']}
        rows={sample}
        onCellCommit={vi.fn()}
        onPasteCells={defaultOnPaste}
      />,
    ))
    await act(async () => { cell('a, row 1').dispatchEvent(makePaste('p\tq\r\nr\ts\r\n')) })
    expect(defaultOnPaste).toHaveBeenCalledWith({
      changes: [
        { row: sample[0], rowIndex: 0, column: 'a', columnIndex: 0, value: 'p' },
        { row: sample[0], rowIndex: 0, column: 'b', columnIndex: 1, value: 'q' },
        { row: sample[1], rowIndex: 1, column: 'a', columnIndex: 0, value: 'r' },
        { row: sample[1], rowIndex: 1, column: 'b', columnIndex: 1, value: 's' },
      ],
      added: [],
    })
  })

  it('supports inline column renaming, masked columns, highlighted columns, custom labels, columnActions, and fillPane', async () => {
    const rename = vi.fn()
      .mockResolvedValueOnce('Duplicate column')
      .mockResolvedValueOnce('Duplicate column')
      .mockResolvedValueOnce(true)
    let resolveDelayedRename!: (outcome: boolean | string) => void
    rename.mockImplementationOnce(() => new Promise(resolve => { resolveDelayedRename = resolve }))
    const rowsData: DataGridRow[] = [{ id: 'r1', values: { c0: 'alice', c1: 's3cr3t' } }]
    const { rerender } = {
      rerender: async (editable: boolean) => {
        await act(async () => root.render(
          <DataRowGrid
            label="Custom"
            columns={['c0', 'c1']}
            rows={editable ? rowsData : rowsData}
            columnLabels={{ c0: 'user', c1: '' }}
            highlightedColumns={['c0']}
            maskedColumns={['c1']}
            fillPane
            columnActions={col => <button type="button" aria-label={`Inspect ${col}`}>?</button>}
            onRenameColumn={editable ? rename : undefined}
            onCellCommit={editable ? vi.fn() : undefined}
          />,
        ))
      },
    }
    await rerender(true)
    expect(container.querySelector('.data-grid-scroll')?.classList.contains('data-grid-scroll-fill')).toBe(true)
    expect(container.querySelectorAll('.data-grid-highlight').length).toBe(2) // th + td
    expect(container.querySelector('button[aria-label="Inspect c0"]')).not.toBeNull()

    // Masked editable cell renders password with autoComplete="off" and no title.
    const secretCell = cell('Column 2, row 1')
    expect(secretCell.type).toBe('password')
    expect(secretCell.getAttribute('autocomplete')).toBe('off')

    // Empty header in columnLabels has '' inside input, while spoken label is 'Column 2'.
    const col1Head = container.querySelector<HTMLInputElement>('input[aria-label="Column 1 name"]')!
    const col2Head = container.querySelector<HTMLInputElement>('input[aria-label="Column 2 name"]')!
    expect(col1Head.value).toBe('user')
    expect(col2Head.value).toBe('')

    await type(col1Head, 'dup')
    await key(col1Head, 'Escape')
    expect(col1Head.value).toBe('user')

    await type(col1Head, 'dup')
    await act(async () => { col1Head.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(rename).toHaveBeenCalledWith('c0', 'dup')
    expect(col1Head.value).toBe('dup')
    expect(col1Head.getAttribute('aria-invalid')).toBe('true')
    expect(container.textContent).toContain('The column was not renamed. Duplicate column')

    await key(col1Head, 'Escape')
    expect(col1Head.value).toBe('user')
    expect(col1Head.getAttribute('aria-invalid')).toBeNull()
    expect(container.textContent).not.toContain('The column was not renamed')

    await type(col1Head, 'dup')
    await act(async () => { col1Head.dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(col1Head.getAttribute('aria-invalid')).toBe('true')
    expect(container.textContent).toContain('The column was not renamed. Duplicate column')

    await type(col1Head, 'user')
    await key(col1Head, 'Enter')
    expect(col1Head.value).toBe('user')
    expect(col1Head.getAttribute('aria-invalid')).toBeNull()
    expect(container.textContent).not.toContain('The column was not renamed')
    expect(rename).toHaveBeenCalledTimes(2)

    await type(col1Head, 'account')
    await key(col1Head, 'Enter')
    expect(rename).toHaveBeenLastCalledWith('c0', 'account')

    // Cancelling with Escape while an async rename is still in flight prevents a late failure notice.
    await type(col1Head, 'pending_cancel')
    await key(col1Head, 'Enter')
    await key(col1Head, 'Escape')
    await act(async () => resolveDelayedRename(false))
    expect(col1Head.value).toBe('user')
    expect(col1Head.getAttribute('aria-invalid')).toBeNull()
    expect(container.textContent).not.toContain('The column was not renamed')

    // Read-only masked cell shows bullets + sr-only label and no title attribute.
    await rerender(false)
    const cells = container.querySelectorAll('tbody td')
    expect(cells[1].textContent).toContain('••••••••Hidden value')
    expect(cells[1].getAttribute('title')).toBeNull()
  })

  it('renders noRowsMessage inside the grid while keeping headers and new row', async () => {
    await act(async () => root.render(
      <DataRowGrid
        label="Empty custom"
        columns={['name']}
        rows={[]}
        onAddRows={vi.fn()}
        noRowsMessage={<div>Custom empty prompt</div>}
      />,
    ))
    expect(container.querySelector('table[aria-label="Empty custom"]')).not.toBeNull()
    expect(container.textContent).toContain('Custom empty prompt')
    expect(cell('name, new row')).toBeTruthy()
  })

  it('keeps the next row being typed and refuses a paste while a row is added', async () => {
    let finish!: (ok: boolean) => void
    const add = vi.fn(() => new Promise<boolean>(resolve => { finish = resolve }))
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email']} rows={rows} onAddRows={add} />))
    await type(cell('id, new row'), 'C-3')
    await type(cell('email, new row'), 'c@x')
    await key(cell('id, new row'), 'Enter')
    await type(cell('id, new row'), 'C-4')
    const paste = new Event('paste', { bubbles: true, cancelable: true }) as Event & { clipboardData: { getData: () => string } }
    paste.clipboardData = { getData: () => 'C-5\te@x\nC-6\tf@x' }
    await act(async () => { cell('email, new row').dispatchEvent(paste) })
    expect(container.textContent).toContain('Nothing was pasted: rows are still being added.')
    await act(async () => finish(true))
    expect(add).toHaveBeenCalledTimes(1)
    expect(cell('id, new row').value).toBe('C-4')
    expect(cell('email, new row').value).toBe('')
  })

  it('keeps a failed cell described by its failure and re-announces repeated saves', async () => {
    const commit = vi.fn().mockResolvedValueOnce(false).mockResolvedValue(true)
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email']} rows={rows} onCellCommit={commit} onAddRows={vi.fn()} />))
    await type(cell('id, row 1'), 'C-9')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    await act(async () => [...container.querySelectorAll('button')].find(button => button.textContent === 'Add row')!.click())
    expect(container.textContent).toContain('Type at least one value')
    expect(document.getElementById(cell('id, row 1').getAttribute('aria-describedby') || '')?.textContent).toContain('id in row 1 was not saved')
    const live = container.querySelector('[aria-live="polite"]')!
    await type(cell('email, row 2'), 'x@y')
    await act(async () => { cell('email, row 2').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    const first = live.textContent
    await type(cell('email, row 2'), 'z@y')
    await act(async () => { cell('email, row 2').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(first).toBe('Saved email in row 2.')
    expect(live.textContent).not.toBe(first)
    expect(live.textContent?.trim()).toBe('Saved email in row 2.')
  })

  it('shows the caller\'s reason for a failed save and offers removing only unused columns', async () => {
    const commit = vi.fn().mockResolvedValue('The row changed while you were editing.')
    const remove = vi.fn().mockResolvedValue(true)
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email', 'region']} rows={rows} onCellCommit={commit} onRemoveColumn={remove} />))
    await type(cell('id, row 1'), 'C-9')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(document.getElementById(cell('id, row 1').getAttribute('aria-describedby') || '')?.textContent).toBe('id in row 1 was not saved. The row changed while you were editing. Press Enter in the cell to try again, or Escape to undo the change.')
    const emptyColumns = container.querySelector('.data-grid-empty-columns[role="group"]')!
    expect([...emptyColumns.querySelectorAll('button')].map(button => button.textContent)).toEqual(['Remove region'])
    expect(document.getElementById(emptyColumns.getAttribute('aria-labelledby') || '')?.textContent).toBe('Columns no row uses:')
    expect([...container.querySelectorAll('thead th')].map(th => th.textContent)).toEqual(['Row#', 'id', 'email', 'region'])
    await act(async () => emptyColumns.querySelector('button')!.click())
    expect(remove).toHaveBeenCalledWith('region')
    // A failure whose row is gone is no longer shown.
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email', 'region']} rows={[rows[1]]} onCellCommit={commit} onRemoveColumn={remove} />))
    expect(container.textContent).not.toContain('was not saved')
  })

  it('asks to press Enter again when a row is added while another is being saved', async () => {
    let finish!: (ok: boolean) => void
    const add = vi.fn(() => new Promise<boolean>(resolve => { finish = resolve }))
    await act(async () => root.render(<DataRowGrid label="Rows" columns={['id', 'email']} rows={rows} onAddRows={add} />))
    await type(cell('id, new row'), 'C-3')
    await key(cell('id, new row'), 'Enter')
    await type(cell('id, new row'), 'C-4')
    await key(cell('id, new row'), 'Enter')
    expect(add).toHaveBeenCalledTimes(1)
    expect(container.textContent).toContain('The previous row is still being added. Press Enter again once it is saved.')
    await act(async () => finish(true))
  })

  it('prunes externally applied cell drafts while preserving unapplied sibling drafts and honors shouldCommitOnUnmount', async () => {
    const commit = vi.fn().mockResolvedValue(true)
    const draftChange = vi.fn()
    let allowUnmountCommit = false
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id', 'email']}
        rows={rows}
        onCellCommit={commit}
        onCellDraftChange={draftChange}
        shouldCommitOnUnmount={() => allowUnmountCommit}
      />,
    ))
    await type(cell('id, row 1'), 'C-1-applied')
    await type(cell('email, row 1'), 'refused-draft@example.test')

    // External flush applies 'id' to rows[0] while refusing 'email': 'id' draft is pruned, 'email' draft stays visible.
    const partiallyUpdatedRows: DataGridRow[] = [
      { id: 'r1', values: { id: 'C-1-applied', email: rows[0].values.email } },
      rows[1],
    ]
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id', 'email']}
        rows={partiallyUpdatedRows}
        onCellCommit={commit}
        onCellDraftChange={draftChange}
        shouldCommitOnUnmount={() => allowUnmountCommit}
      />,
    ))
    expect(cell('id, row 1').value).toBe('C-1-applied')
    expect(cell('email, row 1').value).toBe('refused-draft@example.test')

    // Unmounting while shouldCommitOnUnmount() is false suppresses stale onCellCommit calls
    // while still clearing owned drafts via onCellDraftChange(..., null).
    commit.mockClear()
    draftChange.mockClear()
    await act(async () => root.render(<div />))
    expect(commit).not.toHaveBeenCalled()
    expect(draftChange).toHaveBeenCalledWith(partiallyUpdatedRows[0], 'email', null)

    // Unmounting while shouldCommitOnUnmount() is true commits remaining unblurred cell drafts.
    allowUnmountCommit = true
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id', 'email']}
        rows={rows}
        onCellCommit={commit}
        onCellDraftChange={draftChange}
        shouldCommitOnUnmount={() => allowUnmountCommit}
      />,
    ))
    await type(cell('id, row 1'), 'C-1-legit-unmount')
    await act(async () => root.render(<div />))
    expect(commit).toHaveBeenCalledWith(rows[0], 'id', 'C-1-legit-unmount')

    // Previously failed cell ('id, row 1') whose value is later applied via updated rows prop
    // alongside an unapplied sibling cell draft ('email, row 1') clears its failed state and banner.
    const commitFailOnce = vi.fn().mockResolvedValueOnce(false).mockResolvedValue(true)
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id', 'email']}
        rows={rows}
        onCellCommit={commitFailOnce}
        onCellDraftChange={draftChange}
      />,
    ))
    await type(cell('id, row 1'), 'C-1-failed-then-applied')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(cell('id, row 1').getAttribute('aria-invalid')).toBe('true')
    expect(container.textContent).toContain('was not saved')

    await type(cell('email, row 1'), 'still-pending@example.test')
    const externallyResolvedRows: DataGridRow[] = [
      { id: 'r1', values: { id: 'C-1-failed-then-applied', email: rows[0].values.email } },
      rows[1],
    ]
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id', 'email']}
        rows={externallyResolvedRows}
        onCellCommit={commitFailOnce}
        onCellDraftChange={draftChange}
      />,
    ))
    expect(cell('id, row 1').value).toBe('C-1-failed-then-applied')
    expect(cell('id, row 1').getAttribute('aria-invalid')).toBeNull()
    expect(container.textContent).not.toContain('was not saved')
    expect(cell('email, row 1').value).toBe('still-pending@example.test')
    expect(draftChange).toHaveBeenCalledWith(externallyResolvedRows[0], 'id', null)

    // Typing the original stored value back into a failed cell and blurring clears the failure banner;
    // pressing Escape synchronously clears draftsRef so an immediate same-tick focusout does not commit.
    const commitFailAgain = vi.fn().mockResolvedValueOnce(false).mockResolvedValue(true)
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id', 'email']}
        rows={rows}
        onCellCommit={commitFailAgain}
        onCellDraftChange={draftChange}
      />,
    ))
    await type(cell('id, row 1'), 'C-1-fail-revert')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(container.textContent).toContain('was not saved')
    await type(cell('id, row 1'), 'C-1')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(cell('id, row 1').getAttribute('aria-invalid')).toBeNull()
    expect(container.textContent).not.toContain('was not saved')

    commitFailAgain.mockClear()
    await type(cell('id, row 1'), 'C-1-escape-same-tick')
    await act(async () => {
      cell('id, row 1').dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true }))
    })
    expect(commitFailAgain).not.toHaveBeenCalled()

    // Unmounting with a failed cell clears onCellDraftChange(..., null) without retrying onCellCommit.
    const commitAlwaysFail = vi.fn().mockResolvedValue(false)
    draftChange.mockClear()
    await act(async () => root.render(
      <DataRowGrid
        key="failed-unmount"
        label="Rows"
        columns={['id', 'email']}
        rows={rows}
        onCellCommit={commitAlwaysFail}
        onCellDraftChange={draftChange}
      />,
    ))
    cell('id, row 1').focus()
    await type(cell('id, row 1'), 'C-1-failed-unmount')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(commitAlwaysFail).toHaveBeenCalledTimes(1)
    draftChange.mockClear()
    await act(async () => root.render(<div />))
    expect(commitAlwaysFail).toHaveBeenCalledTimes(1)
    expect(draftChange).toHaveBeenCalledWith(rows[0], 'id', null)

    // Unmounting while an async onCellCommit is in flight does not double-commit and clears onCellDraftChange once settled.
    let resolveInFlightCommit!: (res: boolean) => void
    const asyncCommit = vi.fn().mockImplementation(() => new Promise<boolean>(resolve => {
      resolveInFlightCommit = resolve
    }))
    draftChange.mockClear()
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id', 'email']}
        rows={rows}
        onCellCommit={asyncCommit}
        onCellDraftChange={draftChange}
      />,
    ))
    await type(cell('id, row 1'), 'C-1-async-unmount')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(asyncCommit).toHaveBeenCalledTimes(1)
    draftChange.mockClear()
    await act(async () => root.render(<div />))
    expect(asyncCommit).toHaveBeenCalledTimes(1)
    expect(draftChange).not.toHaveBeenCalled()
    await act(async () => { resolveInFlightCommit(true) })
    expect(draftChange).toHaveBeenCalledWith(rows[0], 'id', null)

    // Deleting a row or removing a column prunes drafts and clears onCellDraftChange,
    // while re-rendering a sparse/inactive cell preserves an in-progress draft.
    const jaggedRows: DataGridRow[] = [
      { id: 'r1', values: { id: 'C-1', email: 'a@example.test' } },
      { id: 'r2', values: { id: 'C-2' } },
    ]
    draftChange.mockClear()
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id', 'email']}
        rows={jaggedRows}
        onCellCommit={commit}
        onCellDraftChange={draftChange}
      />,
    ))
    await type(cell('email, row 2'), 'extended@example.test')
    await type(cell('id, row 1'), 'C-1-removed-row')
    // Re-rendering with a fresh sparse row object keeps the typed draft on inactive email, row 2.
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id', 'email']}
        rows={[{ ...jaggedRows[0] }, { id: 'r2', values: { id: 'C-2' } }]}
        onCellCommit={commit}
        onCellDraftChange={draftChange}
      />,
    ))
    expect(cell('email, row 2').value).toBe('extended@example.test')

    // Deleting row r1 and removing column 'email' prunes both drafts and notifies null.
    draftChange.mockClear()
    await act(async () => root.render(
      <DataRowGrid
        label="Rows"
        columns={['id']}
        rows={[{ id: 'r2', values: { id: 'C-2' } }]}
        onCellCommit={commit}
        onCellDraftChange={draftChange}
      />,
    ))
    expect(draftChange).toHaveBeenCalledWith({ id: 'r1', values: {} }, 'id', null)
    expect(draftChange).toHaveBeenCalledWith({ id: 'r2', values: { id: 'C-2' } }, 'email', null)

    // Seeding initialDrafts under React StrictMode keeps the visible draft without firing onCellCommit on mount,
    // registers ownership via onCellDraftChange, and commits once on real unmount.
    const strictCommit = vi.fn().mockResolvedValue(true)
    draftChange.mockClear()
    await act(async () => root.render(
      <StrictMode>
        <DataRowGrid
          key="strict-seeded"
          label="Rows"
          columns={['id', 'email']}
          rows={rows}
          initialDrafts={{ 'r1\u0000id': 'C-1-seeded' }}
          onCellCommit={strictCommit}
          onCellDraftChange={draftChange}
        />
      </StrictMode>,
    ))
    expect(cell('id, row 1').value).toBe('C-1-seeded')
    expect(strictCommit).not.toHaveBeenCalled()
    expect(draftChange).toHaveBeenCalledWith(rows[0], 'id', 'C-1-seeded')
    draftChange.mockClear()
    await act(async () => root.render(<div />))
    expect(strictCommit).toHaveBeenCalledTimes(1)
    expect(strictCommit).toHaveBeenCalledWith(rows[0], 'id', 'C-1-seeded')
    expect(draftChange).toHaveBeenCalledWith(rows[0], 'id', null)

    // Typing a newer draft while an async onCellCommit is in flight and unmounting without blur/Enter
    // commits the newer draft once the in-flight commit settles.
    const settleQueue: Array<(res: boolean) => void> = []
    const queuedAsyncCommit = vi.fn().mockImplementation(() => new Promise<boolean>(resolve => {
      settleQueue.push(resolve)
    }))
    draftChange.mockClear()
    await act(async () => root.render(
      <DataRowGrid
        key="async-newer-draft-unmount"
        label="Rows"
        columns={['id', 'email']}
        rows={rows}
        onCellCommit={queuedAsyncCommit}
        onCellDraftChange={draftChange}
      />,
    ))
    await type(cell('id, row 1'), 'C-1-async-v1')
    await act(async () => { cell('id, row 1').dispatchEvent(new FocusEvent('focusout', { bubbles: true })) })
    expect(queuedAsyncCommit).toHaveBeenCalledTimes(1)
    expect(queuedAsyncCommit).toHaveBeenNthCalledWith(1, rows[0], 'id', 'C-1-async-v1')
    // Type v2 without pressing Enter or blurring while v1 is still in flight, then unmount.
    await type(cell('id, row 1'), 'C-1-async-v2')
    draftChange.mockClear()
    await act(async () => root.render(<div />))
    expect(queuedAsyncCommit).toHaveBeenCalledTimes(1)
    expect(draftChange).not.toHaveBeenCalled()
    await act(async () => { settleQueue[0]?.(true) })
    expect(queuedAsyncCommit).toHaveBeenCalledTimes(2)
    expect(queuedAsyncCommit).toHaveBeenNthCalledWith(2, rows[0], 'id', 'C-1-async-v2')
    // Draft stays registered while the post-unmount v2 async commit is still pending.
    expect(draftChange).not.toHaveBeenCalled()
    await act(async () => { settleQueue[1]?.(true) })
    expect(draftChange).toHaveBeenCalledWith(rows[0], 'id', null)

    // Direct unmount with an unblurred draft and an async onCellCommit defers onCellDraftChange(..., null) until settled.
    let settleDirectUnmountCommit!: (res: boolean) => void
    const directAsyncUnmountCommit = vi.fn().mockImplementation(() => new Promise<boolean>(resolve => {
      settleDirectUnmountCommit = resolve
    }))
    draftChange.mockClear()
    await act(async () => root.render(
      <DataRowGrid
        key="direct-async-unmount"
        label="Rows"
        columns={['id', 'email']}
        rows={rows}
        onCellCommit={directAsyncUnmountCommit}
        onCellDraftChange={draftChange}
      />,
    ))
    await type(cell('id, row 1'), 'C-1-direct-unmount-async')
    draftChange.mockClear()
    await act(async () => root.render(<div />))
    expect(directAsyncUnmountCommit).toHaveBeenCalledTimes(1)
    expect(draftChange).not.toHaveBeenCalled()
    await act(async () => { settleDirectUnmountCommit(true) })
    expect(draftChange).toHaveBeenCalledWith(rows[0], 'id', null)
  })

  it('invokes onScrollNearBottom when scrolled near the bottom or when rows fit a non-zero viewport', async () => {
    const onScrollNearBottom = vi.fn()
    const rows: DataGridRow[] = Array.from({ length: 10 }, (_, index) => ({
      id: `row-${index + 1}`,
      values: { name: `Row ${index + 1}` },
    }))

    // Zero-height JSDOM element does not auto-trigger on mount.
    await act(async () => root.render(
      <DataRowGrid label="Paged rows" columns={['name']} rows={rows} onScrollNearBottom={onScrollNearBottom} />,
    ))
    expect(onScrollNearBottom).not.toHaveBeenCalled()

    const scrollEl = container.querySelector('.data-grid-scroll') as HTMLDivElement
    Object.defineProperty(scrollEl, 'scrollHeight', { configurable: true, value: 1000 })
    Object.defineProperty(scrollEl, 'clientHeight', { configurable: true, value: 200 })

    // Scrolling near top does not trigger.
    scrollEl.scrollTop = 100
    await act(async () => {
      scrollEl.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(onScrollNearBottom).not.toHaveBeenCalled()

    // Scrolling within 120px of bottom triggers.
    scrollEl.scrollTop = 720
    await act(async () => {
      scrollEl.dispatchEvent(new Event('scroll', { bubbles: true }))
    })
    expect(onScrollNearBottom).toHaveBeenCalledTimes(1)

    // Non-zero viewport where content already fits triggers on row count change.
    Object.defineProperty(scrollEl, 'scrollHeight', { configurable: true, value: 150 })
    Object.defineProperty(scrollEl, 'clientHeight', { configurable: true, value: 200 })
    await act(async () => root.render(
      <DataRowGrid label="Paged rows" columns={['name']} rows={rows.slice(0, 3)} onScrollNearBottom={onScrollNearBottom} />,
    ))
    expect(onScrollNearBottom).toHaveBeenCalledTimes(2)
  })

  it('keeps the new-row entry in tfoot, provides + Add blank row, resizes columns including details, clears cells, filters values, and bulk deletes selected rows', async () => {
    const onCellCommit = vi.fn().mockResolvedValue(true)
    const onCellClear = vi.fn().mockResolvedValue(true)
    const onAddRows = vi.fn().mockResolvedValue(true)
    const onAddBlankRow = vi.fn().mockResolvedValue(true)
    const onRowsDelete = vi.fn().mockResolvedValue(true)
    const rows: DataGridRow[] = [
      { id: 'r1', values: { name: 'Alice', region: 'east' }, details: 'Active · v1 · just now' },
      { id: 'r2', values: { name: 'Bob', region: 'west' }, details: 'Active · v2 · 2m ago' },
      { id: 'r3', values: { name: 'Carol' }, details: 'Active · v1 · 5m ago' },
    ]
    await act(async () => root.render(
      <DataRowGrid
        label="Interactive dataset"
        columns={['name', 'region']}
        rows={rows}
        detailsLabel="Status, version and last update"
        searchable
        sortable
        filterable
        clearCellToUnset
        selectableRows
        columnBadges={{ name: 'Script' }}
        filterActions={<button type="button" className="btn btn-sm btn-primary">Save filtered as data pool</button>}
        onCellCommit={onCellCommit}
        onCellClear={onCellClear}
        onAddRows={onAddRows}
        onAddBlankRow={onAddBlankRow}
        onRowsDelete={onRowsDelete}
      />,
    ))

    // Sticky new row lives inside tfoot, while + Add blank row sits in the top toolbar.
    expect(container.querySelector('tfoot tr.data-grid-new-row')).not.toBeNull()
    expect(container.textContent).toContain('Script')
    const addBlankBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === '+ Add blank row')!
    await act(async () => addBlankBtn.click())
    expect(onAddBlankRow).toHaveBeenCalledTimes(1)

    // Enable Show row details and resize the details column via keyboard ArrowRight.
    const showDetailsCheckbox = container.querySelector<HTMLInputElement>('.data-grid-toggle input[type="checkbox"]')!
    await act(async () => showDetailsCheckbox.click())
    const detailsResize = container.querySelector<HTMLButtonElement>('button[aria-label="Resize Status, version and last update column"]')!
    await act(async () => {
      detailsResize.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', shiftKey: true, bubbles: true }))
    })
    const detailsHeader = detailsResize.closest('th')!
    expect(detailsHeader.className).toContain('data-grid-resized')
    expect(detailsHeader.style.width).toBe('328px')

    // Column filter popover filters to region = (Blank) and reveals Save filtered action.
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Filter region"]')!.click())
    const popover = container.querySelector('.data-grid-filter-popover')!
    const blankCheckbox = Array.from(popover.querySelectorAll<HTMLLabelElement>('label.data-grid-filter-option'))
      .find(l => l.textContent?.includes('(Blank)'))!
      .querySelector<HTMLInputElement>('input[type="checkbox"]')!
    await act(async () => blankCheckbox.click())
    expect(container.querySelectorAll('tbody tr[data-grid-row]')).toHaveLength(1)
    expect(container.textContent).toContain('Save filtered as data pool')
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Remove region filter"]')!.click())
    expect(container.querySelectorAll('tbody tr[data-grid-row]')).toHaveLength(3)

    // Inline clear button unsets the cell via onCellClear.
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Clear region, row 1"]')!.click())
    expect(onCellClear).toHaveBeenCalledWith(rows[0], 'region')

    // Range Shift+Click selects rows 1..3 and bulk deletes them.
    const row1Box = container.querySelector<HTMLInputElement>('input[aria-label="Select row 1"]')!
    const row3Box = container.querySelector<HTMLInputElement>('input[aria-label="Select row 3"]')!
    await act(async () => row1Box.click())
    await act(async () => {
      row3Box.dispatchEvent(new MouseEvent('click', { bubbles: true, shiftKey: true }))
    })
    const bulkBtn = Array.from(container.querySelectorAll('button')).find(b => b.textContent === 'Delete selected (3)')!
    await act(async () => bulkBtn.click())
    expect(onRowsDelete).toHaveBeenCalledWith(['r1', 'r2', 'r3'])
  })

  it('guards block paste during column filters/controlled sort, suppresses column removal during external filter, and prunes hidden selections', async () => {
    const onPasteCells = vi.fn().mockResolvedValue(true)
    const onRemoveColumn = vi.fn().mockResolvedValue(true)
    const rows: DataGridRow[] = [
      { id: 'r1', values: { name: 'Alice', region: 'east' } },
      { id: 'r2', values: { name: 'Bob', region: 'west' } },
    ]
    await act(async () => root.render(
      <DataRowGrid
        label="Guarded grid"
        columns={['name', 'region', 'unused']}
        rows={rows}
        searchable
        filterable
        externalFilter
        sort={{ column: 'name', direction: 'asc' }}
        onSortChange={() => {}}
        selectableRows
        onCellCommit={vi.fn()}
        onRowsDelete={vi.fn()}
        onPasteCells={onPasteCells}
        onRemoveColumn={onRemoveColumn}
      />,
    ))

    // externalFilter=true suppresses Remove unused column button.
    expect(container.textContent).not.toContain('Remove unused')

    // Controlled sort blocks block paste.
    const cell = container.querySelector<HTMLInputElement>('input[aria-label="name, row 1"]')!
    const paste = new Event('paste', { bubbles: true, cancelable: true }) as Event & { clipboardData: { getData: (type: string) => string } }
    paste.clipboardData = { getData: () => 'name\tregion\nX\tY\n' }
    await act(async () => { cell.dispatchEvent(paste) })
    expect(onPasteCells).not.toHaveBeenCalled()
    expect(container.textContent).toContain('Clear the search, column filters, and column sort before pasting')

    // Filter popover sets data-escape-closes-menu="true" for outer modal safety.
    await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="Filter region"]')!.click())
    expect(container.querySelector('.data-grid-filter-popover')?.getAttribute('data-escape-closes-menu')).toBe('true')

    // Selecting row 1 then hiding it via external rows update prunes Delete selected.
    await act(async () => container.querySelector<HTMLInputElement>('input[aria-label="Select row 1"]')!.click())
    expect(container.textContent).toContain('Delete selected (1)')
    await act(async () => root.render(
      <DataRowGrid
        label="Guarded grid"
        columns={['name', 'region']}
        rows={[rows[1]]}
        searchable
        filterable
        selectableRows
        onRowsDelete={vi.fn()}
      />,
    ))
    expect(container.textContent).not.toContain('Delete selected')
  })

  it('keeps focus inside the filter popover search input after Clear so Escape closes only the popover', async () => {
    const onParentKeyDown = vi.fn()
    container.addEventListener('keydown', onParentKeyDown)
    try {
      await act(async () => {
        root.render(
          <DataRowGrid
            label="Filter focus grid"
            rows={[
              { id: 'r1', values: { tier: 'gold' } },
              { id: 'r2', values: { tier: 'silver' } },
            ]}
            columns={['tier']}
            filterable
            columnFilters={{ tier: ['gold'] }}
            onColumnFiltersChange={() => {}}
          />,
        )
      })

      const filterBtn = container.querySelector<HTMLButtonElement>('button[aria-label^="Filter tier"]')
      expect(filterBtn).toBeTruthy()
      await act(async () => {
        filterBtn?.click()
      })

      const clearBtn = Array.from(container.querySelectorAll<HTMLButtonElement>('.data-grid-filter-popover button')).find(
        (b) => b.textContent?.trim() === 'Clear',
      )
      expect(clearBtn).toBeTruthy()
      await act(async () => {
        clearBtn?.click()
      })

      const searchInput = container.querySelector<HTMLInputElement>('.data-grid-filter-popover input[type="search"]')
      expect(searchInput).toBeTruthy()
      expect(document.activeElement).toBe(searchInput)

      await act(async () => {
        searchInput!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      })

      expect(container.querySelector('.data-grid-filter-popover')).toBeNull()
      expect(onParentKeyDown).not.toHaveBeenCalled()
    } finally {
      container.removeEventListener('keydown', onParentKeyDown)
    }
  })

  it('switches cleanly to another column filter popover on synthetic click without closing', async () => {
    await act(async () => {
      root.render(
        <DataRowGrid
          label="Multi filter switch grid"
          rows={[
            { id: 'r1', values: { region: 'east', tier: 'gold' } },
            { id: 'r2', values: { region: 'west', tier: 'silver' } },
          ]}
          columns={['region', 'tier']}
          filterable
          onColumnFiltersChange={() => {}}
        />,
      )
    })

    const regionBtn = container.querySelector<HTMLButtonElement>('button[aria-label^="Filter region"]')!
    const tierBtn = container.querySelector<HTMLButtonElement>('button[aria-label^="Filter tier"]')!
    await act(async () => { regionBtn.click() })
    expect(container.querySelector('.data-grid-filter-popover')?.getAttribute('aria-label')).toBe('Filter region')

    // Synthetic click (e.g., keyboard Enter/Space on another column's filter button) must open tier rather than closing.
    await act(async () => { tierBtn.click() })
    expect(container.querySelector('.data-grid-filter-popover')?.getAttribute('aria-label')).toBe('Filter tier')
  })
})

