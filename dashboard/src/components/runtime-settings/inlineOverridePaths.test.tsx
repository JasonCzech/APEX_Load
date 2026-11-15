// @vitest-environment jsdom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it } from 'vitest'
import { AfterInlineFields } from './AfterInlineFields'
import { createInlineOverridePaths } from './inlineOverridePaths'

;(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('inline override paths', () => {
  it('matches a prefix and the paths under it, not a sibling sharing its spelling', () => {
    const inline = createInlineOverridePaths()
    inline.add('http.max_redirects')
    inline.addPrefix('http.default_headers')
    expect(inline.has('http.max_redirects')).toBe(true)
    expect(inline.has('http.default_headers')).toBe(true)
    expect(inline.has('http.default_headers.X-Trace')).toBe(true)
    expect(inline.has('http.default_headers_extra')).toBe(false)
    expect(inline.has('http.keep_alive')).toBe(false)
  })

  it('lists only the paths no field shows even when the list is placed before the fields', () => {
    const listed = ['http.max_redirects', 'http.keep_alive', 'http.default_headers.X-Trace']
    function Tab() {
      const inline = createInlineOverridePaths()
      const field = (path: string) => {
        inline.add(path)
        return <span key={path} data-field={path} />
      }
      return (
        <div>
          <AfterInlineFields>{() => <p data-testid="others">{listed.filter(path => !inline.has(path)).join(',')}</p>}</AfterInlineFields>
          {field('http.max_redirects')}
          {(inline.addPrefix('http.default_headers'), field('http.default_headers'))}
        </div>
      )
    }
    const container = document.createElement('div')
    const root = createRoot(container)
    act(() => root.render(<Tab />))
    expect(container.querySelector('[data-testid="others"]')?.textContent).toBe('http.keep_alive')
    act(() => root.unmount())
  })
})
