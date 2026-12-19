package httpcontract

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

func validateAuthType(authType string) error {
	switch strings.ToLower(strings.TrimSpace(authType)) {
	case "", "none", "noauth", "inherit", "basic", "bearer", "digest", "ntlm", "negotiate", "negotiate_any":
		return nil
	case "kerberos":
		return fmt.Errorf("unsupported HTTP auth type %q: Kerberos tickets are not supported; use negotiate (Negotiate with NTLM) or an external auth flow", authType)
	default:
		return fmt.Errorf("unsupported HTTP auth type %q", authType)
	}
}

func ExactConfigInteger(value any) (int64, error) {
	switch typed := value.(type) {
	case int:
		return int64(typed), nil
	case int64:
		return typed, nil
	case int32:
		return int64(typed), nil
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed || typed < math.MinInt64 || typed > math.MaxInt64 {
			return 0, fmt.Errorf("not an integer")
		}
		return int64(typed), nil
	case float32:
		converted := float64(typed)
		if math.IsNaN(converted) || math.IsInf(converted, 0) || math.Trunc(converted) != converted {
			return 0, fmt.Errorf("not an integer")
		}
		return int64(typed), nil
	case json.Number:
		return typed.Int64()
	case string:
		return strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
	default:
		return 0, fmt.Errorf("not an integer")
	}
}

// NetworkLink is a resolved network-simulation profile: one-way latency (the
// shaper adds it once on the request and once on the response) and a rate for
// each direction. Zero means unlimited or no delay.
type NetworkLink struct {
	LatencyMS    int
	DownloadKbps int
	UploadKbps   int
}

// networkPresets is the one table of named link presets. HTTP shaping, browser
// emulation, script validation and the configuration catalog all read it.
var networkPresets = []struct {
	name string
	link NetworkLink
}{
	{"56k", NetworkLink{LatencyMS: 120, DownloadKbps: 56, UploadKbps: 56}},
	{"dsl", NetworkLink{LatencyMS: 50, DownloadKbps: 1536, UploadKbps: 1536}},
	{"t1", NetworkLink{LatencyMS: 20, DownloadKbps: 1544, UploadKbps: 1544}},
	{"10mbps", NetworkLink{LatencyMS: 5, DownloadKbps: 10240, UploadKbps: 10240}},
	{"3g", NetworkLink{LatencyMS: 150, DownloadKbps: 1600, UploadKbps: 768}},
	{"4g", NetworkLink{LatencyMS: 85, DownloadKbps: 9000, UploadKbps: 9000}},
	{"lte", NetworkLink{LatencyMS: 35, DownloadKbps: 12000, UploadKbps: 12000}},
	{"5g_sub6", NetworkLink{LatencyMS: 20, DownloadKbps: 100000, UploadKbps: 20000}},
	{"5g_mmwave", NetworkLink{LatencyMS: 10, DownloadKbps: 1000000, UploadKbps: 50000}},
	{"fiber", NetworkLink{LatencyMS: 2, DownloadKbps: 1000000, UploadKbps: 1000000}},
}

// NetworkPresetNames lists the preset names in table order.
func NetworkPresetNames() []string {
	names := make([]string, len(networkPresets))
	for index, preset := range networkPresets {
		names[index] = preset.name
	}
	return names
}

// NetworkPreset returns a named preset's link. Names match without regard to
// case or surrounding space.
func NetworkPreset(name string) (NetworkLink, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, preset := range networkPresets {
		if preset.name == name {
			return preset.link, true
		}
	}
	return NetworkLink{}, false
}

// DirectionKbps is the rate one direction runs at: its own value when set,
// otherwise the shared bandwidth_kbps.
func DirectionKbps(directionKbps, bandwidthKbps int) int {
	if directionKbps > 0 {
		return directionKbps
	}
	return bandwidthKbps
}

// ResolveNetworkLink resolves network-simulation settings as HTTP shaping
// applies them. Preset mode uses the preset's numbers and ignores explicit
// values; custom mode uses the explicit values, where a direction's own rate
// wins over bandwidth_kbps for that direction. Any other mode is unshaped.
func ResolveNetworkLink(mode, preset string, latencyMS, bandwidthKbps, downloadKbps, uploadKbps int) NetworkLink {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "preset":
		link, _ := NetworkPreset(preset)
		return link
	case "custom":
		return NetworkLink{
			LatencyMS:    latencyMS,
			DownloadKbps: DirectionKbps(downloadKbps, bandwidthKbps),
			UploadKbps:   DirectionKbps(uploadKbps, bandwidthKbps),
		}
	}
	return NetworkLink{}
}

func DefaultHeaders(config map[string]any) map[string]string {
	headers := make(map[string]string)
	if values, ok := config["default_headers"].(map[string]string); ok {
		for key, value := range values {
			headers[key] = value
		}
	}
	AddTypedHeaderUnlessOverridden(headers, "User-Agent", config["user_agent"])
	AddTypedHeaderUnlessOverridden(headers, "Accept-Encoding", config["accept_encoding"])
	AddTypedHeaderUnlessOverridden(headers, "Accept-Language", config["accept_language"])
	return headers
}

func TypedDefaultHeaders(config map[string]any) map[string]string {
	headers := make(map[string]string)
	AddTypedHeaderUnlessOverridden(headers, "User-Agent", config["user_agent"])
	AddTypedHeaderUnlessOverridden(headers, "Accept-Encoding", config["accept_encoding"])
	AddTypedHeaderUnlessOverridden(headers, "Accept-Language", config["accept_language"])
	return headers
}

func MergeDefaultHeaders(typed, authored map[string]string) map[string]string {
	headers := make(map[string]string, len(typed)+len(authored))
	for name, value := range authored {
		headers[name] = value
	}
	for name, value := range typed {
		AddTypedHeaderUnlessOverridden(headers, name, value)
	}
	return headers
}

func AddTypedHeaderUnlessOverridden(headers map[string]string, name string, raw any) {
	value, ok := raw.(string)
	if !ok || value == "" {
		return
	}
	for existing := range headers {
		if strings.EqualFold(strings.TrimSpace(existing), name) {
			return
		}
	}
	headers[name] = value
}
