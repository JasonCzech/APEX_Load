//go:build multirun_audit_regression

package generatorrpc

import (
	"testing"
)

func TestMultirunAudit_H7_SameScriptDifferentOverridesCollideInGeneratorCache(t *testing.T) {
	cache := newScriptCacheManager(16, 4<<20)
	scriptID := "shared-script-id"
	pinned := map[string]struct{}{scriptID: {}}

	docA := []byte(`{"name":"s","protocol":"http","config":{"pacing":{"type":"fixed_interval","interval_ms":250}}}`)
	docB := []byte(`{"name":"s","protocol":"http","config":{"pacing":{"type":"fixed_interval","interval_ms":500}}}`)

	if err := cache.put(scriptID, docA, "sha-a", pinned); err != nil {
		t.Fatalf("initial stage failed: %v", err)
	}
	if err := cache.put(scriptID, docB, "sha-b", pinned); err != nil {
		t.Fatalf("concurrent run with runtime override collided in generator script cache (H7): %v", err)
	}
}
