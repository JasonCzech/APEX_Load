package dsl

import "testing"

func TestAllAuthorConfigFieldsAndOptionsHaveRichHelp(t *testing.T) {
	richByPath := make(map[string]ConfigFieldRichHelp)
	for _, entry := range ConfigRichHelp() {
		richByPath[entry.Path] = entry
	}
	for _, field := range ConfigCatalog() {
		hasAuthor := false
		for _, s := range field.Scopes {
			if s == "author" {
				hasAuthor = true
				break
			}
		}
		if !hasAuthor {
			continue
		}
		entry, ok := richByPath[field.Path]
		if !ok {
			t.Errorf("author config field %q has no ConfigRichHelp entry", field.Path)
			continue
		}
		if entry.WhatItDoes == "" {
			t.Errorf("ConfigRichHelp %q has empty WhatItDoes", field.Path)
		}
		for _, opt := range field.Options {
			if entry.OptionNotes == nil {
				t.Errorf("ConfigRichHelp %q missing OptionNotes for catalog options %v", field.Path, field.Options)
				break
			}
			if note, exists := entry.OptionNotes[opt]; !exists || note == "" {
				t.Errorf("ConfigRichHelp %q missing non-empty OptionNotes entry for option %q", field.Path, opt)
			}
		}
	}
}

func TestActionCatalogFieldsAllDocumented(t *testing.T) {
	for _, spec := range AllActionSpecs() {
		if spec.Summary == "" {
			t.Errorf("AllActionSpecs %q has empty Summary", spec.Type)
		}
		for _, f := range spec.Fields {
			if f.Doc == "" {
				t.Errorf("AllActionSpecs %q field %q has empty Doc", spec.Type, f.Name)
			}
		}
	}
	for _, f := range CommonActionFields() {
		if f.Doc == "" {
			t.Errorf("CommonActionFields %q has empty Doc", f.Name)
		}
	}
}

func TestHelpCatalogCoversKeywordsParametersAndTemplates(t *testing.T) {
	doc := HelpCatalog()
	if len(doc.ConfigFields) == 0 {
		t.Fatal("HelpCatalog().ConfigFields is empty")
	}
	if len(doc.Keywords) == 0 {
		t.Fatal("HelpCatalog().Keywords is empty")
	}
	if len(doc.Templates) == 0 {
		t.Fatal("HelpCatalog().Templates is empty")
	}

	kwSeen := make(map[string]struct{}, len(doc.Keywords))
	for _, kw := range doc.Keywords {
		if kw.Scope == "" || kw.Key == "" {
			t.Fatalf("keyword entry missing scope or key: %+v", kw)
		}
		id := kw.Scope + "." + kw.Key
		if _, dup := kwSeen[id]; dup {
			t.Fatalf("duplicate keyword %q", id)
		}
		kwSeen[id] = struct{}{}
		if kw.Label == "" || kw.Summary == "" || kw.WhatItDoes == "" {
			t.Errorf("keyword %q missing label/summary/what_it_does", id)
		}
	}

	paramCatalog := ParameterCatalog()
	for _, pf := range paramCatalog.Fields {
		if _, ok := LookupDSLKeywordHelp("parameter", pf.Name); !ok {
			t.Errorf("ParameterCatalog field %q missing parameter keyword help", pf.Name)
		}
	}
	for _, dsf := range paramCatalog.DataSourceFields {
		if _, ok := LookupDSLKeywordHelp("data_source", dsf.Name); !ok {
			t.Errorf("ParameterCatalog data source field %q missing data_source keyword help", dsf.Name)
		}
	}

	tplSeen := make(map[string]struct{}, len(doc.Templates))
	for _, tpl := range doc.Templates {
		if tpl.Key == "" || tpl.Syntax == "" || tpl.WhatItDoes == "" {
			t.Fatalf("incomplete template help entry: %+v", tpl)
		}
		if _, dup := tplSeen[tpl.Key]; dup {
			t.Fatalf("duplicate template help key %q", tpl.Key)
		}
		tplSeen[tpl.Key] = struct{}{}
	}
}

func TestLookupDSLKeywordAndTemplateHelp(t *testing.T) {
	kw, ok := LookupDSLKeywordHelp("action", "extractors")
	if !ok || kw.Scope != "action" || kw.Key != "extractors" {
		t.Fatalf("LookupDSLKeywordHelp(action, extractors) = (%+v, %v)", kw, ok)
	}
	kwDotted, ok := LookupDSLKeywordHelp("", "extractor.on_miss")
	if !ok || kwDotted.Scope != "extractor" || kwDotted.Key != "on_miss" {
		t.Fatalf("LookupDSLKeywordHelp(\"\", extractor.on_miss) = (%+v, %v)", kwDotted, ok)
	}
	kwBare, ok := LookupDSLKeywordHelp("", "protocol")
	if !ok || kwBare.Scope != "script" || kwBare.Key != "protocol" {
		t.Fatalf("LookupDSLKeywordHelp(\"\", protocol) = (%+v, %v)", kwBare, ok)
	}
	if _, ok := LookupDSLKeywordHelp("script", ""); ok {
		t.Fatal("expected empty key lookup to fail")
	}

	// Mutating copy returned by LookupDSLKeywordHelp must not mutate catalog.
	if kw.OptionNotes != nil {
		kw.OptionNotes["tamper"] = "bad"
	} else if kwDotted.OptionNotes != nil {
		kwDotted.OptionNotes["tamper"] = "bad"
		fresh, _ := LookupDSLKeywordHelp("extractor", "on_miss")
		if _, leaked := fresh.OptionNotes["tamper"]; leaked {
			t.Fatal("LookupDSLKeywordHelp leaked mutable OptionNotes map")
		}
	}

	for _, tc := range []struct {
		expr    string
		wantKey string
		wantOk  bool
	}{
		{"{{fn.random(1,100)}}", "fn.random", true},
		{"fn.random_string(16)", "fn.random_string", true},
		{"{{fn.uuid()}}", "fn.uuid", true},
		{"{{fn.uuid.v4}}", "fn.uuid", true},
		{"{{fn.timestamp.rfc3339()}}", "fn.timestamp.rfc3339", true},
		{"{{fn.timestamp.iso8601()}}", "fn.timestamp.iso8601", true},
		{"{{param.customer_id}}", "param", true},
		{"{{secret.db_password}}", "secret", true},
		{"{{var.csrf_token}}", "var", true},
		{"{{data.users.email}}", "data", true},
		{"{{file.payload}}", "file", true},
		{"{{env.BASE_URL}}", "env", true},
		{"{{run.id}}", "run.id", true},
		{"", "", false},
		{"{{}}", "", false},
		{"{{unknown.foo}}", "", false},
	} {
		got, ok := LookupDSLTemplateHelp(tc.expr)
		if ok != tc.wantOk || got.Key != tc.wantKey {
			t.Errorf("LookupDSLTemplateHelp(%q) = (%q, %v), want (%q, %v)", tc.expr, got.Key, ok, tc.wantKey, tc.wantOk)
		}
	}
}
