import { describe, expect, it } from 'vitest'

import { githubImportNotices, importWarningsText } from './importSaveWarnings'

describe('importWarningsText', () => {
  it('is empty without warnings', () => {
    expect(importWarningsText(undefined)).toBe('')
    expect(importWarningsText([' '])).toBe('')
  })

  it('lists the first three warnings and how many more', () => {
    expect(importWarningsText(['a'])).toBe(' Needs attention: a')
    expect(importWarningsText(['a', 'b', 'c', 'd', 'e'])).toBe(' Needs attention: a · b · c · and 2 more')
  })
})

describe('githubImportNotices', () => {
  const warning = 'script "Orders": dataset "users" links the data pool "Accounts", which this project does not have'
  it('says what a GitHub import needs in the editor it opens, and leaves the library without a stale notice', () => {
    expect(githubImportNotices('Orders', [warning], true)).toEqual({ library: '', editor: `Imported "Orders" from GitHub. Needs attention: ${warning}` })
    expect(githubImportNotices('Orders', [], true)).toEqual({ library: 'Imported "Orders" from GitHub.' })
    expect(githubImportNotices('Orders', [warning], false)).toEqual({ library: `Imported "Orders" from GitHub. Needs attention: ${warning}` })
  })
})
