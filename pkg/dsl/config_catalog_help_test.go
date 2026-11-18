package dsl

import (
	"slices"
	"strings"
	"testing"
)

func TestAuthorScopeConfigFieldsHaveDescriptions(t *testing.T) {
	for _, field := range ConfigCatalog() {
		if !slices.Contains(field.Scopes, ConfigScopeAuthor) {
			continue
		}
		if strings.TrimSpace(field.Description) == "" {
			t.Errorf("author-scope config field %s is missing Description", field.Path)
		}
	}
}

func TestConfigRichHelpRegistryMatchesCatalog(t *testing.T) {
	seen := make(map[string]struct{})
	for _, entry := range ConfigRichHelp() {
		if _, dup := seen[entry.Path]; dup {
			t.Fatalf("duplicate ConfigRichHelp entry for %s", entry.Path)
		}
		seen[entry.Path] = struct{}{}

		field, ok := ConfigFieldForPath(entry.Path)
		if !ok {
			t.Fatalf("ConfigRichHelp path %s does not exist in ConfigCatalog", entry.Path)
		}
		if !slices.Contains(field.Scopes, ConfigScopeAuthor) {
			t.Errorf("ConfigRichHelp path %s does not include author scope (scopes=%v)", entry.Path, field.Scopes)
		}
		if strings.TrimSpace(entry.WhatItDoes) == "" {
			t.Errorf("ConfigRichHelp %s has empty WhatItDoes", entry.Path)
		}
		for opt, note := range entry.OptionNotes {
			if !slices.Contains(field.Options, opt) {
				t.Errorf("ConfigRichHelp %s has OptionNotes key %q not in field Options %v", entry.Path, opt, field.Options)
			}
			if strings.TrimSpace(note) == "" {
				t.Errorf("ConfigRichHelp %s option %q has empty note", entry.Path, opt)
			}
		}
	}

	got, ok := ConfigRichHelpForPath("http.tls.min_version")
	if !ok || got.Path != "config.http.tls.min_version" {
		t.Fatalf("ConfigRichHelpForPath(without prefix) = (%+v, %v)", got, ok)
	}
	if _, ok := ConfigRichHelpForPath(""); ok {
		t.Fatal("ConfigRichHelpForPath(\"\") unexpectedly matched")
	}

	// Verify cloning prevents callers from mutating shared OptionNotes.
	if got.OptionNotes != nil {
		got.OptionNotes["1.2"] = "mutated"
		fresh, _ := ConfigRichHelpForPath("config.http.tls.min_version")
		if fresh.OptionNotes["1.2"] == "mutated" {
			t.Fatal("ConfigRichHelpForPath leaked mutable map reference")
		}
	}
}
