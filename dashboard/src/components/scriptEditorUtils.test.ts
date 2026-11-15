import { describe, expect, it, vi } from 'vitest'

const { downloadTextFileBlobMock } = vi.hoisted(() => ({
  downloadTextFileBlobMock: vi.fn(),
}))

vi.mock('../utils/fileUtils', () => ({
  downloadTextFile: downloadTextFileBlobMock,
}))

import {
	buildParameterizeSelectionRequest,
	buildReplayStartPayload,
	createReplaySessionId,
  countUniqueColumnValues,
  detectInlineDataDelimiter,
  downloadTextFile,
  findJsonStringOccurrences,
  formatNetworkEntries,
  inferDelimiter,
  isDefiniteReplayStartRejection,
  parseInlineData,
  parseReplayStartRefusal,
  parseReplayVariablesText,
  resolveJsonStringSelection,
  stringifyInlineData,
} from './scriptEditorUtils'
import { type ReplayPreflight, type ScriptDefinition } from '../types/scripts'
import { ApiError } from '../hooks/apiClient'

describe('downloadTextFile', () => {
  it('returns the shared save outcome instead of dropping the promise', async () => {
    downloadTextFileBlobMock.mockResolvedValueOnce('cancelled')

    await expect(downloadTextFile('content', 'script.json')).resolves.toBe('cancelled')
    expect(downloadTextFileBlobMock).toHaveBeenCalledWith('content', 'script.json')
  })
})

describe('resolveJsonStringSelection', () => {
  const text = JSON.stringify(
    { script: { name: 'Order Flow', config: { base_url: 'https://api.example.com' } } },
    null,
    2,
  )
  const offsetsOf = (needle: string) => {
    const from = text.indexOf(needle)
    return { from, to: from + needle.length }
  }

  it('accepts a selection inside a string value and clamps to the interior', () => {
    const { from, to } = offsetsOf('Order Flow')
    const result = resolveJsonStringSelection(text, from, to)
    expect(result.ok).toBe(true)
    expect(result.selectedText).toBe('Order Flow')
    expect(text.slice(result.innerFrom, result.innerTo)).toBe('Order Flow')
  })

  it('accepts a partial selection inside a string value', () => {
    const { from, to } = offsetsOf('api.example.com')
    const result = resolveJsonStringSelection(text, from, to)
    expect(result.ok).toBe(true)
    expect(result.selectedText).toBe('api.example.com')
  })

  it('clamps a selection that includes the surrounding quotes', () => {
    const { from, to } = offsetsOf('"Order Flow"')
    const result = resolveJsonStringSelection(text, from, to)
    expect(result.ok).toBe(true)
    expect(result.selectedText).toBe('Order Flow')
  })

  it('rejects a selection over a property key', () => {
    const { from, to } = offsetsOf('base_url')
    expect(resolveJsonStringSelection(text, from, to).ok).toBe(false)
  })

  it('rejects a selection that spans structural tokens', () => {
    const from = text.indexOf('Order Flow') + 'Order Flow'.length
    const to = text.indexOf('base_url')
    expect(to).toBeGreaterThan(from)
    expect(resolveJsonStringSelection(text, from, to).ok).toBe(false)
  })

  it('rejects an empty selection', () => {
    const from = text.indexOf('Order Flow')
    expect(resolveJsonStringSelection(text, from, from).ok).toBe(false)
  })
})

describe('buildParameterizeSelectionRequest', () => {
  const text = JSON.stringify(
    { script: { name: 'Order Flow', config: { base_url: 'https://api.example.com' } } },
    null,
    2,
  )

  it('returns the clamped range and text for a string-value selection', () => {
    const from = text.indexOf('api.example.com')
    const to = from + 'api.example.com'.length
    const request = buildParameterizeSelectionRequest(text, from, to)
    expect(request).not.toBeNull()
    expect(request?.selectedText).toBe('api.example.com')
    expect(text.slice(request!.start, request!.end)).toBe('api.example.com')
  })

  it('returns null for a property-key selection', () => {
    const from = text.indexOf('base_url')
    expect(buildParameterizeSelectionRequest(text, from, from + 'base_url'.length)).toBeNull()
  })

  it('returns null for an empty selection', () => {
    const from = text.indexOf('Order Flow')
    expect(buildParameterizeSelectionRequest(text, from, from)).toBeNull()
  })
})

describe('findJsonStringOccurrences', () => {
  it('finds exact values in nested objects and arrays', () => {
    const text = JSON.stringify({
      config: { base_url: 'https://api.example.com' },
      actions: [
        { target: '/login', headers: { referer: '/login' } },
        { target: '/orders' },
        { target: '/login' },
      ],
    }, null, 2)
    const occurrences = findJsonStringOccurrences(text, '/login')

    expect(occurrences.map(occurrence => occurrence.path)).toEqual([
      '$.actions[0].target',
      '$.actions[0].headers.referer',
      '$.actions[2].target',
    ])
    expect(occurrences.every(occurrence => text.slice(occurrence.from, occurrence.to) === '/login')).toBe(true)
  })

  it('ignores JSON property keys', () => {
    const text = JSON.stringify({ token: 'value', nested: { token: 'value' } }, null, 2)

    expect(findJsonStringOccurrences(text, 'token')).toEqual([])
    expect(findJsonStringOccurrences(text, 'value')).toHaveLength(2)
  })

  it('ignores partial string-value matches', () => {
    const text = JSON.stringify({ exact: 'demo', partial: 'demo-user', array: ['demo'] }, null, 2)

    expect(findJsonStringOccurrences(text, 'demo').map(occurrence => occurrence.path)).toEqual([
      '$.exact',
      '$.array[0]',
    ])
  })

  it('handles escaped JSON strings safely', () => {
    const text = JSON.stringify({ first: 'a"b', second: 'a"b', other: 'a\\b' }, null, 2)
    const escapedNeedle = 'a\\"b'
    const occurrences = findJsonStringOccurrences(text, escapedNeedle)

    expect(occurrences).toHaveLength(2)
    expect(occurrences.map(occurrence => occurrence.value)).toEqual(['a"b', 'a"b'])
    expect(occurrences.every(occurrence => occurrence.rawText === escapedNeedle)).toBe(true)
  })

  it('keeps numeric-looking object keys in the syntax-tree path order', () => {
    const text = '{"10":"same","2":"same","nested":{"1":"same"}}'

    expect(findJsonStringOccurrences(text, 'same').map(occurrence => occurrence.path)).toEqual([
      '$["10"]',
      '$["2"]',
      '$.nested["1"]',
    ])
  })

  it('retains duplicate object properties instead of misaligning later paths', () => {
    const text = '{"duplicate":"same","duplicate":"same","after":{"target":"same"}}'

    expect(findJsonStringOccurrences(text, 'same').map(occurrence => occurrence.path)).toEqual([
      '$.duplicate',
      '$.duplicate',
      '$.after.target',
    ])
  })
})

describe('scriptEditorUtils replay handoff helpers', () => {
  it('creates a canonical UUIDv4 when randomUUID is unavailable', () => {
    const fallbackCrypto = {
      getRandomValues: (values: Uint8Array) => {
        values.fill(0xab)
        return values
      },
    } as unknown as Crypto
    const id = createReplaySessionId(fallbackCrypto)
    expect(id).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
  })

  it('leaves replay session allocation to the server without secure crypto', () => {
    expect(createReplaySessionId(null)).toBe('')
  })

  it('reconciles timeout and server failures but clears definite client rejections', () => {
    expect(isDefiniteReplayStartRejection({ status: 408 })).toBe(false)
    expect(isDefiniteReplayStartRejection({ status: 503 })).toBe(false)
    expect(isDefiniteReplayStartRejection({ status: 409 })).toBe(true)
    expect(isDefiniteReplayStartRejection({ status: 422 })).toBe(true)
  })

  describe('parseReplayStartRefusal', () => {
    const gate = (index: number) => `init[${index}] "web_set_sockets_option_${index}": execution blocker legacy_tls_replacement blocks replay until the imported behavior is resolved`
    const preflight: ReplayPreflight = { valid: false, action_count: 3, expected_action_count: 3, data_source_count: 0, parameter_count: 0, issues: [gate(0), gate(2)] }
    const blockedText = `script replay is blocked: ${gate(0)}; ${gate(2)}`

    it('reads the stored-script gate refusal with its gates and the saved copy\'s preflight', () => {
      const refusal = parseReplayStartRefusal(new ApiError(blockedText, 400, { error: blockedText, code: 'script_replay_blocked', gate_scope: 'stored_script', issues: [gate(0), gate(2)], preflight }))
      expect(refusal).toEqual({ status: 400, message: blockedText, preflight, gateIssues: [gate(0), gate(2)], warnings: [], gateScope: 'stored_script' })
    })

    it('reads a request-time readiness refusal by its preflight', () => {
      const refusal = parseReplayStartRefusal(new ApiError('Bad Request', 400, { script_id: 'script-1', valid: false, issues: ['Script name is required.'], warnings: ['w'], preflight }))
      expect(refusal).toMatchObject({ status: 400, preflight, gateIssues: [], warnings: ['w'], gateScope: 'request' })
    })

    it('reads the session start\'s 409 gate refusal as judging the request', () => {
      const refusal = parseReplayStartRefusal(new ApiError(blockedText, 409, { error: blockedText, code: 'script_replay_blocked', issues: [gate(0)] }))
      expect(refusal).toEqual({ status: 409, message: blockedText, gateIssues: [gate(0)], warnings: [], gateScope: 'request' })
    })

    it('splits an older controller\'s bare stored-gate text into its gates', () => {
      const refusal = parseReplayStartRefusal(new ApiError(blockedText, 400, { error: blockedText }))
      expect(refusal).toEqual({ status: 400, message: blockedText, gateIssues: [gate(0), gate(2)], warnings: [], gateScope: 'stored_script' })
    })

    it('leaves transport failures, timeouts, server errors and unrelated rejections as errors', () => {
      expect(parseReplayStartRefusal(new TypeError('network connection closed'))).toBeNull()
      expect(parseReplayStartRefusal(new ApiError(blockedText, 503, { error: blockedText, preflight }))).toBeNull()
      expect(parseReplayStartRefusal(new ApiError('request timed out', 408, { preflight }))).toBeNull()
      expect(parseReplayStartRefusal(new ApiError('invalid replay options', 422, { error: 'invalid replay options' }))).toBeNull()
      expect(parseReplayStartRefusal(null)).toBeNull()
    })
  })

  it('parses replay variables text into string values', () => {
    expect(parseReplayVariablesText('')).toBeUndefined()
    expect(parseReplayVariablesText('{}')).toBeUndefined()
    expect(parseReplayVariablesText('{"token":"abc","count":3,"empty":null}')).toEqual({
      token: 'abc',
      count: '3',
      empty: '',
    })
  })

  it('rejects non-object replay variables', () => {
    expect(() => parseReplayVariablesText('[]')).toThrow('Replay variables must be a JSON object')
    expect(() => parseReplayVariablesText('"token"')).toThrow('Replay variables must be a JSON object')
  })

  it('builds a browser replay payload with normalized browser defaults', () => {
    const script: ScriptDefinition = {
      name: 'Mobile Checkout',
      version: '1.0.0',
      protocol: 'browser',
      config: {
        base_url: 'https://shop.example.com',
        browser: {
          engine: 'webkit',
          headless: false,
          device_profile: 'iphone_15_pro',
          touch_mode: true,
          orientation: 'portrait',
          client_metrics: true,
          capture_screenshots: 'on_failure',
          viewport: { width: 393 },
        },
      },
      actions: [],
    }

    expect(buildReplayStartPayload(script, {
      projectId: 'project-1',
      groupName: '  ',
      replaySessionId: 'replay-1',
      variables: { token: 'abc' },
      ignoreThinkTime: true,
      startPaused: true,
    })).toEqual({
      group_name: 'Mobile Checkout-replay',
      project_id: 'project-1',
      replay_session_id: 'replay-1',
      ignore_think_time: true,
      start_paused: true,
      variables: { token: 'abc' },
      script: expect.objectContaining({
        name: 'Mobile Checkout',
        project_id: 'project-1',
      }),
      browser: {
        engine: 'webkit',
        headless: false,
        slow_mo_ms: undefined,
        user_agent: undefined,
        device_profile: 'iphone_15_pro',
        touch_mode: true,
        orientation: 'portrait',
        client_metrics: true,
        capture_screenshots: 'per_action',
        viewport: { width: 393, height: 900 },
      },
    })
  })

  it('builds a non-browser replay payload without browser-only options', () => {
    const script: ScriptDefinition = {
      name: 'API Smoke',
      version: '1.0.0',
      protocol: 'http',
      config: { base_url: 'https://api.example.com' },
      actions: [],
      project_id: 'existing-project',
    }

    expect(buildReplayStartPayload(script, {
      projectId: 'project-1',
      groupName: 'api-group',
      ignoreThinkTime: false,
      startPaused: true,
    })).toEqual({
      group_name: 'api-group',
      project_id: 'project-1',
      replay_session_id: undefined,
      ignore_think_time: false,
      start_paused: undefined,
      variables: undefined,
      script: { ...script, project_id: 'project-1' },
      browser: undefined,
    })
  })

  it('detects comma and tab inline data delimiters', () => {
    expect(detectInlineDataDelimiter('username,password\nalice,secret')).toBe(',')
    expect(detectInlineDataDelimiter('username\tpassword\nalice\tsecret')).toBe('\t')
    expect(detectInlineDataDelimiter('username\nalice')).toBeNull()
  })

  it('resolves the delimiter the way the engine does', () => {
    const tabData = 'username\tpassword\nalice\tsecret'

    expect(inferDelimiter({
      name: 'users',
      type: 'csv',
      path: '',
      strategy: 'sequential',
      delimiter: 'auto',
      first_row_header: true,
      inline_data: tabData,
    })).toBe('\t')

    expect(parseInlineData({
      name: 'users',
      type: 'csv',
      path: '',
      strategy: 'sequential',
      delimiter: ',',
      first_row_header: true,
      inline_data: tabData,
    }).columns).toEqual(['username\tpassword'])

    expect(parseInlineData({
      name: 'users',
      type: 'csv',
      path: '',
      strategy: 'sequential',
      delimiter: 'comma',
      first_row_header: true,
      inline_data: tabData,
    }).columns).toEqual(['username\tpassword'])
  })

  it('treats a missing first_row_header as no header', () => {
    const missing = parseInlineData({ name: 'u', type: 'csv', strategy: 'sequential', delimiter: 'comma', inline_data: 'a,b\n1,2' } as never)
    expect(missing).toEqual({ columns: ['col_1', 'col_2'], rows: [['a', 'b'], ['1', '2']] })

    const explicit = parseInlineData({ name: 'u', type: 'csv', strategy: 'sequential', delimiter: 'comma', first_row_header: true, inline_data: 'a,b\n1,2' })
    expect(explicit).toEqual({ columns: ['a', 'b'], rows: [['1', '2']] })
  })
})

describe('countUniqueColumnValues', () => {
  const parsed = {
    columns: ['city', 'country'],
    rows: [
      ['Paris', 'France'],
      ['Lyon', 'France'],
      ['Paris', 'France'],
      ['', ''],
    ],
  }

  it('returns 0 for empty data', () => {
    expect(countUniqueColumnValues({ columns: ['a'], rows: [] }, [0])).toBe(0)
  })

  it('counts distinct values in the mapped column', () => {
    // city column: Paris, Lyon, Paris, '' -> 2 distinct non-empty
    expect(countUniqueColumnValues(parsed, [0])).toBe(2)
    // country column: France x3, '' -> 1 distinct
    expect(countUniqueColumnValues(parsed, [1])).toBe(1)
  })

  it('counts distinct across multiple mapped columns', () => {
    // (Paris,France),(Lyon,France),(Paris,France),(,) -> 2 distinct non-empty combos
    expect(countUniqueColumnValues(parsed, [0, 1])).toBe(2)
  })

  it('falls back to all columns when no indexes are supplied', () => {
    expect(countUniqueColumnValues(parsed, [])).toBe(2)
  })
})

describe('stringifyInlineData multi-row seeding', () => {
  const source = {
    name: 'auto_params',
    type: 'csv',
    path: '',
    strategy: 'sequential',
    delimiter: 'auto',
    first_row_header: true,
  } as const

  it('emits a header plus every seed row, keeping the detected value in the first row', () => {
    const columns = ['user_id', 'email']
    // Mirrors the editor's auto_params build: row 0 holds detected literals, extra rows blank.
    const rows = [
      ['12345', 'jane@example.test'],
      ['', ''],
      ['', ''],
    ]

    const csv = stringifyInlineData(source, columns, rows)
    const lines = csv.split('\n')
    expect(lines[0]).toBe('user_id,email')
    expect(lines[1]).toBe('12345,jane@example.test')
    expect(lines).toHaveLength(4) // header + 3 seed rows

    // Round-trips back through parseInlineData (blank rows are preserved, not dropped).
    const reparsed = parseInlineData({ ...source, inline_data: csv })
    expect(reparsed.columns).toEqual(columns)
    expect(reparsed.rows[0]).toEqual(['12345', 'jane@example.test'])
    expect(reparsed.rows).toHaveLength(3)
  })
})

describe('formatNetworkEntries', () => {
  it('appends the negotiated protocol only when browser evidence recorded one', () => {
    const evidence = { version: 4, protocol: 'h3' } as never
    expect(formatNetworkEntries([
      { method: 'GET', status_code: 200, url: 'https://cdn.example/app.js', duration_ms: 12, browser_evidence: evidence },
      { method: 'GET', status_code: 200, url: 'https://cdn.example/app.css', duration_ms: 8, browser_evidence: { version: 4, protocol_unavailable_reason: 'cached' } as never },
      { url: 'https://cdn.example/legacy.png' },
    ])).toBe('GET 200 https://cdn.example/app.js 12.0 ms · HTTP/3 (QUIC)\nGET 200 https://cdn.example/app.css 8.0 ms\nGET https://cdn.example/legacy.png')
  })
})
