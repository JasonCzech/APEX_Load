// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { request } from '../hooks/apiClient'
import { setCachedDslParameterCatalog } from './dslParameterCatalog'
import ParameterOverrideDialog from './ParameterOverrideDialog'

vi.mock('../hooks/apiClient', () => ({
  request: vi.fn(),
}))

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

const mockedRequest = vi.mocked(request)

describe('ParameterOverrideDialog', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
    setCachedDslParameterCatalog(null)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    setCachedDslParameterCatalog(null)
    vi.clearAllMocks()
  })

  it('renders ParameterForm using the fallback catalog while loading or when catalog fetch fails', async () => {
    mockedRequest.mockRejectedValue(new Error('offline'))

    await act(async () => {
      root.render(
        <ParameterOverrideDialog
          groupName="Buyers"
          layer="run"
          inherited={{ name: 'limit', type: 'random_number', min: 1, max: 10 }}
          dataSources={[]}
          parameterNames={['limit']}
          onApply={vi.fn()}
          onClose={vi.fn()}
          returnFocusSelector="button"
        />,
      )
    })

    expect(document.body.textContent).toContain('using built-in field definitions')
    expect(document.body.querySelector('input[aria-label="Maximum for limit"]')).not.toBeNull()
  })
})
