import { describe, expect, it } from 'vitest'
import { parseTargetQueryParams, serializeTargetQueryParams } from './urlQueryParamsModel'

describe('urlQueryParamsModel', () => {
  it.each([
    {
      name: 'empty target',
      target: '',
      expectedBase: '',
      expectedHash: '',
      expectedParams: [],
    },
    {
      name: 'path without query string',
      target: '/api/v1/orders/{{param.order_id}}',
      expectedBase: '/api/v1/orders/{{param.order_id}}',
      expectedHash: '',
      expectedParams: [],
    },
    {
      name: 'URL with DSL templates, duplicate keys, bare flag, and hash fragment',
      target: 'https://shop.example/search?q={{param.term}}&tag=alpha&tag=beta&debug&token={{var.csrf}}#results',
      expectedBase: 'https://shop.example/search',
      expectedHash: '#results',
      expectedParams: [
        { key: 'q', value: '{{param.term}}', hasEquals: true, raw: 'q={{param.term}}' },
        { key: 'tag', value: 'alpha', hasEquals: true, raw: 'tag=alpha' },
        { key: 'tag', value: 'beta', hasEquals: true, raw: 'tag=beta' },
        { key: 'debug', value: '', hasEquals: false, raw: 'debug' },
        { key: 'token', value: '{{var.csrf}}', hasEquals: true, raw: 'token={{var.csrf}}' },
      ],
    },
    {
      name: 'query delimiters inside {{fn.*}} template arguments do not split parameters',
      target: '/items?cursor={{fn.coalesce("a?b=1&c=2#frag")}}&limit=25',
      expectedBase: '/items',
      expectedHash: '',
      expectedParams: [
        { key: 'cursor', value: '{{fn.coalesce("a?b=1&c=2#frag")}}', hasEquals: true, raw: 'cursor={{fn.coalesce("a?b=1&c=2#frag")}}' },
        { key: 'limit', value: '25', hasEquals: true, raw: 'limit=25' },
      ],
    },
  ])('parses $name cleanly', ({ target, expectedBase, expectedHash, expectedParams }) => {
    const parsed = parseTargetQueryParams(target)
    expect(parsed.basePath).toBe(expectedBase)
    expect(parsed.hash).toBe(expectedHash)
    expect(parsed.params).toEqual(expectedParams)
  })

  it('preserves unedited raw parameters byte-for-byte while encoding edited literals and keeping {{...}} verbatim', () => {
    const original = '/oauth/authorize?redirect_uri=https%3A%2F%2Fapp.example%2Fcb%2B1&scope=read+write&state={{fn.uuid()}}#login'
    const parsed = parseTargetQueryParams(original)
    expect(parsed.params[0].value).toBe('https://app.example/cb+1')

    // Round-trip without edits is exact byte-for-byte
    expect(serializeTargetQueryParams(parsed.basePath, parsed.params, parsed.hash)).toBe(original)

    // Edit second parameter to include spaces, &, =, and a {{param.*}} token; first parameter stays byte-identical
    const nextParams = [
      parsed.params[0],
      { key: 'filter', value: 'a&b=1 {{param.user_role}}', hasEquals: true },
      parsed.params[2],
    ]
    expect(serializeTargetQueryParams(parsed.basePath, nextParams, parsed.hash)).toBe(
      '/oauth/authorize?redirect_uri=https%3A%2F%2Fapp.example%2Fcb%2B1&filter=a%26b%3D1%20{{param.user_role}}&state={{fn.uuid()}}#login',
    )
  })

  it('handles malformed percent-escapes without throwing URIError and strips trailing ? when all params are removed', () => {
    const parsed = parseTargetQueryParams('/bad?broken=%ZZ%20ok&keep=1#top')
    expect(parsed.params[0].value).toBe('%ZZ ok')
    expect(serializeTargetQueryParams(parsed.basePath, [], parsed.hash)).toBe('/bad#top')
  })

  it('ignores trailing/consecutive ampersands without creating phantom blank params or dangling ?', () => {
    const trailing = parseTargetQueryParams('/orders?a=1&&b=2&#frag')
    expect(trailing.params).toEqual([
      { key: 'a', value: '1', hasEquals: true, raw: 'a=1' },
      { key: 'b', value: '2', hasEquals: true, raw: 'b=2' },
    ])
    expect(serializeTargetQueryParams(trailing.basePath, [{ key: '', value: '', hasEquals: true, raw: '' }], '#frag')).toBe('/orders#frag')

    // Nested {{...}} and unclosed {{ remain balanced and safe on serialization
    const nested = parseTargetQueryParams('/items?expr={{fn.wrap({{param.id}})}}&raw={{unclosed')
    expect(nested.params[0].value).toBe('{{fn.wrap({{param.id}})}}')
    expect(
      serializeTargetQueryParams('/items', [
        { key: 'expr', value: '{{fn.wrap({{param.id}})}}', hasEquals: true },
        { key: 'raw', value: '{{unclosed', hasEquals: true },
      ]),
    ).toBe('/items?expr={{fn.wrap({{param.id}})}}&raw=%7B%7Bunclosed')
  })
})
