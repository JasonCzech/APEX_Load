import type { HTTP3PreflightResult } from '../../types'
import { formatMs } from './runReportModel'

// The load generators' facts as the Infrastructure card words them
// (RunReportDiagnostics, part "generators"), shared with its report block.

// in_errors already counts each receive-buffer drop (Linux), so the total is
// input errors plus send-buffer drops.
export function udpDropTotal(delta: { receive_buffer_errors: number; send_buffer_errors: number; in_errors: number }): number {
  return Math.max(delta.in_errors, delta.receive_buffer_errors) + delta.send_buffer_errors
}

export function preflightSource(source: string, region?: string): string {
  return region ? `${source} (${region})` : source
}

export function preflightResultText(result: HTTP3PreflightResult): string {
  if (result.skipped) return `Not checked: ${result.skipped}`
  if (result.ok) return `Handshake completed in ${formatMs(result.handshake_ms)}${result.address ? ` to ${result.address}` : ''}`
  const message = result.error ?? ''
  const reason = !result.error_class || message.includes(result.error_class) ? message || 'unknown error' : message ? `${result.error_class}: ${message}` : result.error_class
  return `Failed (${reason})`
}
