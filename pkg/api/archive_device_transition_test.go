package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// The engine's own tags come on top of the four promoted extractions: a
// row with four promoted dimensions and a device transition keeps all five.
func TestArchivedTransactionKeepsEngineTagsBesideFourPromotedDimensions(t *testing.T) {
	item := &TransactionEvent{ActionName: "Search", PropertyDimensions: map[string]string{
		"tier": "gold", "region": "east", "plan": "pro", "channel": "app",
		protocol.DeviceTransitionDimension: "true",
		protocol.BrowserIterationDimension: protocol.IterationWarm,
	}}
	sanitizeArchivedTransaction(item)
	if len(item.PropertyDimensions) != 6 || item.PropertyDimensions[protocol.DeviceTransitionDimension] != "true" {
		t.Fatalf("dimensions = %v", item.PropertyDimensions)
	}
	item.PropertyDimensions["fifth"] = "x"
	sanitizeArchivedTransaction(item)
	if item.PropertyDimensions != nil {
		t.Fatalf("five promoted dimensions were kept: %v", item.PropertyDimensions)
	}
}
