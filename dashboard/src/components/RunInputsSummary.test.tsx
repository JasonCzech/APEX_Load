// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { TestRunManifest } from '../types'
import RunInputsSummary, { type RunInputsSnapshot } from './RunInputsSummary'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

// Compile-time check: TestRunManifest['inputs'] must stay structurally assignable to RunInputsSummary.
const _manifestInputsTypeCheck: RunInputsSnapshot | null | undefined = ({} as TestRunManifest).inputs
void _manifestInputsTypeCheck

describe('RunInputsSummary', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(async () => {
    await act(async () => {
      root.unmount()
    })
    container.remove()
  })

  it('lists each group data and parameters with what overrode them', async () => {
    const inputs: RunInputsSnapshot = {
      groups: [{
        name: 'Buyers',
        data: [
          { alias: 'users', columns: ['email', 'tier'], source: 'data_pool', pool_name: 'Customers', strategy: 'unique', replaces_script_source: true },
          { alias: 'orders', source: 'missing' },
          { alias: 'accounts', source: 'data_pool', pool_name: 'Other accounts', replaces_script_source: true, replaced_source_type: 'data_pool' },
        ],
        parameters: [
          { name: 'region', effective: { name: 'region', type: 'list', values: ['east', 'west'], selection: 'random' }, overridden_fields: { selection: 'plan_entry', start_row: 'run' } },
          { name: 'user', effective: { name: 'user', type: 'file', data_source: 'users', column: 'email' } },
          { name: 'lg_alias', effective: { name: 'lg_alias', type: 'hostname', values: ['  ', 'lg-01.example.test'] } },
          { name: 'gen_stale', effective: { name: 'gen_stale', type: 'random_string', values: ['stale'], data_source: 'users' } },
        ],
      }],
    }
    await act(async () => root.render(<RunInputsSummary inputs={inputs} />))

    const text = container.textContent || ''
    expect(text).toContain('Inputs')
    expect(text).toContain('Buyers')
    expect(text).toContain("Data pool Customers · replaces the script's data source")
    // A binding that replaces a script's link says it replaces the script's data pool.
    expect(text).toContain("Data pool Other accounts · replaces the script's data pool")
    expect(text).toContain('email, tier')
    expect(text).toContain('Unique rows')
    expect(text).toContain('Not supplied')
    expect(text).toContain('2 inline values')
    expect(text).toContain('1 inline value')
    expect(text).toContain('Generated at runtime')
    expect(text).toContain('selection (execution plan), start row (this run)')
    expect(text).toContain('users → email')
    expect(text).toContain('None')
    expect(text).not.toContain('east')
  })

  it('says when the manifest has no snapshot, and when the run has no inputs', async () => {
    await act(async () => root.render(<RunInputsSummary inputs={undefined} />))
    expect(container.textContent).toContain('No inputs recorded.')

    await act(async () => root.render(<RunInputsSummary inputs={{ groups: [{ name: 'A' }] }} />))
    expect(container.textContent).toContain('No inputs.')
  })

  it('announces loading', async () => {
    await act(async () => root.render(<RunInputsSummary inputs={null} loading />))
    const status = container.querySelector('[role="status"]')
    expect(status?.textContent).toBe('Loading inputs…')
  })

  it('uses the heading level it is given', async () => {
    await act(async () => root.render(
      <RunInputsSummary
        inputs={{ groups: [{ name: 'Checkout', data: [{ alias: 'users', source: 'script' }] }] }}
        headingLevel={4}
      />,
    ))
    expect(container.querySelector('h4')?.textContent).toBe('Inputs')
    expect(container.querySelector('h5')?.textContent).toBe('Checkout')
  })

  it('formats live table row selection strategies distinctly from snapshot data pools', async () => {
    await act(async () => root.render(
      <RunInputsSummary
        inputs={{
          groups: [{
            name: 'Workers',
            data: [
              { alias: 'snapshot_pop', source: 'data_pool', pool_name: 'Customers', strategy: 'pop' },
              { alias: 'live_pop', source: 'live_table', strategy: 'pop' },
              { alias: 'project_lease', source: 'project_table', project_table_id: 'tbl-1', strategy: 'lease' },
              { alias: 'live_next', source: 'live_table', strategy: 'next' },
              { alias: 'live_manual', source: 'project_table', project_table_id: 'tbl-2', strategy: 'manual' },
            ],
          }],
        }}
      />,
    ))
    const text = container.textContent || ''
    expect(text).toContain('Each row once')
    expect(text).toContain('Remove next row')
    expect(text).toContain('Lease a work item')
    expect(text).toContain('Read next row')
    expect(text).toContain('Use explicit script actions')
  })
})
