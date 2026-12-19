package httpcontract

// NetworkShapingActive reports whether network-simulation settings shape
// traffic: a preset or custom mode that resolves to latency or a rate in
// either direction, or any jitter or loss.
func NetworkShapingActive(mode, preset string, latencyMS, bandwidthKbps, downloadKbps, uploadKbps, jitterMS int, packetLossPct float64) bool {
	link := ResolveNetworkLink(mode, preset, latencyMS, bandwidthKbps, downloadKbps, uploadKbps)
	return link.LatencyMS > 0 || link.DownloadKbps > 0 || link.UploadKbps > 0 || jitterMS > 0 || packetLossPct > 0
}
