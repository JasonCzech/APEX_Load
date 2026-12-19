package dsl

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/protocol/httpcontract"
)

// validNetworkPreset reports whether name is one of the shared network
// presets (httpcontract.NetworkPresetNames). Validation matches the stored
// name exactly, as it always has.
func validNetworkPreset(name string) bool {
	return isAllowedValue(name, httpcontract.NetworkPresetNames()...)
}

// networkPresetList names the presets for a validation message, e.g.
// "56k, dsl, t1, or fiber".
func networkPresetList() string {
	names := httpcontract.NetworkPresetNames()
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + ", or " + names[len(names)-1]
}
