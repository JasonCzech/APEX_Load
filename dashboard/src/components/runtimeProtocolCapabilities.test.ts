import { describe, expect, it } from 'vitest'

import {
  baseUrlFieldLabel,
  formatScriptProtocolLabel,
  getRuntimeProtocolCapabilities,
  httpTransportTabIsAvailable,
  isUnrunnableLegacyHTTPProtocol,
  runtimeSettingsSectionIsAvailable,
} from './runtimeProtocolCapabilities'

describe('runtimeProtocolCapabilities', () => {
  it.each([
    {
      protocol: 'http',
      context: {},
      expected: { http: true, httpTransport: true, browserEmulation: true, requiresBaseURL: true, webSocketSettings: false },
    },
    {
      protocol: 'HTTP/3',
      context: { webSocketSteps: true },
      expected: { http: true, httpTransport: true, browserEmulation: true, requiresBaseURL: true, webSocketSettings: true },
    },
    {
      protocol: 'browser',
      context: {},
      expected: { browser: true, httpTransport: true, browserEmulation: false, requiresBaseURL: true, webSocketSettings: false },
    },
    {
      protocol: 'grpc',
      context: {},
      expected: { grpc: true, httpTransport: false, requiresBaseURL: true },
    },
    {
      protocol: 'jms-solace',
      context: {},
      expected: { jms: true, requiresBaseURL: false, httpTransport: false },
    },
    {
      protocol: 'kafka',
      context: {},
      expected: { kafka: true, requiresBaseURL: false },
    },
    {
      protocol: 'java_vuser',
      context: {},
      expected: { javaVuser: true, requiresBaseURL: false, httpTransport: false },
    },
    {
      protocol: '',
      context: {},
      expected: { http: false, httpTransport: false, requiresBaseURL: true },
    },
  ])('derives capabilities for $protocol', ({ protocol, context, expected }) => {
    expect(getRuntimeProtocolCapabilities(protocol, context)).toMatchObject(expected)
  })

  it.each([
    { section: 'script_config' as const, protocol: 'kafka', context: {}, expected: true },
    { section: 'http' as const, protocol: 'soap', context: {}, expected: true },
    { section: 'browser_emulation' as const, protocol: 'browser', context: {}, expected: false },
    { section: 'browser_emulation' as const, protocol: 'java_http', context: {}, expected: true },
    { section: 'web_runtime' as const, protocol: 'http/2', context: {}, expected: true },
    { section: 'web_runtime' as const, protocol: 'database', context: {}, expected: false },
    { section: 'websocket' as const, protocol: 'http', context: {}, expected: false },
    { section: 'websocket' as const, protocol: 'http', context: { webSocketSteps: true }, expected: true },
    { section: 'java_vuser' as const, protocol: 'java_vuser', context: {}, expected: true },
  ])('checks section $section availability for $protocol', ({ section, protocol, context, expected }) => {
    expect(runtimeSettingsSectionIsAvailable(section, protocol, context)).toBe(expected)
  })

  it.each([
    { tab: 'request_defaults' as const, protocol: 'http', expected: true },
    { tab: 'browser' as const, protocol: 'http', expected: false },
    { tab: 'browser' as const, protocol: 'browser', expected: true },
    { tab: 'tls' as const, protocol: 'browser', expected: false },
  ])('checks HTTP transport tab $tab availability for $protocol', ({ tab, protocol, expected }) => {
    expect(httpTransportTabIsAvailable(tab, protocol)).toBe(expected)
  })

  it.each([
    ['https', true],
    [' WEB_HTTP ', true],
    ['web', true],
    ['http', false],
    ['', false],
    [undefined, false],
  ])('identifies unrunnable legacy protocol %s as %s', (protocol, expected) => {
    expect(isUnrunnableLegacyHTTPProtocol(protocol)).toBe(expected)
  })

  it.each([
    ['http', 'HTTP API'],
    ['java_vuser', 'Java VUser'],
    [' JAVA_VUSER ', 'Java VUser'],
    ['grpc', 'gRPC'],
    ['custom', 'CUSTOM'],
  ])('formats protocol label %s as %s', (protocol, expected) => {
    expect(formatScriptProtocolLabel(protocol)).toBe(expected)
  })

  it.each([
    ['grpc', 'gRPC target'],
    [' WebSocket ', 'WebSocket URL'],
    ['http', 'Base URL'],
    [undefined, 'Base URL'],
  ])('returns base URL field label for %s as %s', (protocol, expected) => {
    expect(baseUrlFieldLabel(protocol)).toBe(expected)
  })
})
