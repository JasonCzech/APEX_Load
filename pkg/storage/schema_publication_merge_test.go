package storage

import (
	"testing"
)

func TestPublicationMergeManagementSourceRefusesProviderConfiguration(t *testing.T) {
	_, source, _ := managementFixture(t)
	for name, mutate := range map[string]func(*MonitorSource){
		"provider connection": func(m *MonitorSource) { m.ConnectionID = "provider-connection" },
		"provider executor":   func(m *MonitorSource) { m.ExecutorMode = "direct" },
	} {
		t.Run(name, func(t *testing.T) {
			mixed := source
			mutate(&mixed)
			if err := mixed.Validate(); err == nil {
				t.Fatal("management approval admitted unrelated provider execution configuration")
			}
		})
	}
	if err := source.Validate(); err != nil {
		t.Fatal("ordinary management approval lost compatibility", err)
	}
}
