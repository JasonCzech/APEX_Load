import { describe, expect, it } from 'vitest'

import { runtimeConfigField } from '../types/generated/runtimeConfigCatalog'
import { DEBUG_HEADER_MAP_PATH, DEBUG_OVERRIDE_FIELDS } from './debugSessionOverrideFields'

/** The paths the catalog does not let a debug session override. */
function notDebugScoped(paths: readonly string[]): string[] {
  return paths.filter(path => !runtimeConfigField(path)?.scopes.includes('debug'))
}

describe('debug session override fields', () => {
  it('offers only paths the generated catalog scopes to debug sessions', () => {
    // The presence switch of the SOAP timestamp names its own label and group: it is not a catalog path.
    const ownRows = DEBUG_OVERRIDE_FIELDS.filter(field => !runtimeConfigField(field.path)).map(field => field.path)
    expect(ownRows).toEqual(['soap.ws_security.timestamp'])
    expect(notDebugScoped(DEBUG_OVERRIDE_FIELDS.map(field => field.path).filter(path => !ownRows.includes(path)))).toEqual([])
    expect(notDebugScoped([DEBUG_HEADER_MAP_PATH])).toEqual([])
  })

  it('tells a path outside the debug scope', () => {
    expect(notDebugScoped(['native_services.live_tables'])).toEqual(['native_services.live_tables'])
  })
})
