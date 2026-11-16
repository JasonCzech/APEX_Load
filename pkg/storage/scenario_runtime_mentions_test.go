package storage

import (
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestListScenarioRuntimeRowsMentioningFindsRootAndGroupRows(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "mentions.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()
	exerciseScenarioRuntimeRowsMentioning(t, store)
}

// exerciseScenarioRuntimeRowsMentioning is shared by the SQLite and Postgres
// tests: it matches case-insensitively in root and group rows, treats LIKE
// wildcards in a needle literally, and reads rows in bounded chunks.
func exerciseScenarioRuntimeRowsMentioning(t *testing.T, store *SQLiteStore) {
	t.Helper()
	script := &dsl.Script{ID: "script-mentions", Name: "Mentions", Protocol: "http", Version: "1.0",
		Config:  dsl.ScriptConfig{BaseURL: "https://example.test"},
		Actions: []dsl.Action{{Name: "Home", Type: "request", Method: "GET", Target: "/"}}}
	if err := store.SaveScript(script); err != nil {
		t.Fatalf("SaveScript: %v", err)
	}
	save := func(id string, root any, group any) {
		t.Helper()
		scenario := &Scenario{ID: id, Name: id, Duration: "1m", CreatedAt: time.Now(), RuntimeSettings: root}
		if err := store.SaveScenario(scenario, []ScenarioScript{{Order: 0, ScriptID: script.ID, VUsers: 1, RuntimeSettings: group}}); err != nil {
			t.Fatalf("SaveScenario %s: %v", id, err)
		}
	}
	save("scn-root", map[string]any{"env": map[string]any{"TOKEN": "{{secret.APEX_RUNTIME_OVERRIDE_ROOT_AAA}}"}}, nil)
	save("scn-group", nil, map[string]any{"http": map[string]any{"auth": map[string]any{"password": "{{secret.APEX_RUNTIME_OVERRIDE_GROUP_BBB}}"}}})
	save("scn-wild", map[string]any{"env": map[string]any{"NOTE": "100% done_x"}}, nil)
	save("scn-none", map[string]any{"log": map[string]any{"level": "debug"}}, nil)

	ids := func(needles ...string) []string {
		t.Helper()
		mentions, err := store.ListScenarioRuntimeRowsMentioning(needles)
		if err != nil {
			t.Fatalf("ListScenarioRuntimeRowsMentioning(%v): %v", needles, err)
		}
		var out []string
		for _, mention := range mentions {
			out = append(out, mention.ScenarioID)
		}
		sort.Strings(out)
		return out
	}
	if got := ids("apex_runtime_override_root_aaa"); len(got) != 1 || got[0] != "scn-root" {
		t.Fatalf("root row match = %v, want [scn-root]", got)
	}
	if got := ids("APEX_RUNTIME_OVERRIDE_GROUP_BBB"); len(got) != 1 || got[0] != "scn-group" {
		t.Fatalf("group row match = %v, want [scn-group]", got)
	}
	// LIKE wildcards in a needle match only themselves.
	if got := ids("0%_d"); len(got) != 0 {
		t.Fatalf("wildcard needle matched %v, want nothing", got)
	}
	if got := ids("100% done_x"); len(got) != 1 || got[0] != "scn-wild" {
		t.Fatalf("literal %%/_ needle = %v, want [scn-wild]", got)
	}
	// More needles than one chunk still find every row.
	needles := []string{"apex_runtime_override_group_bbb"}
	for i := 0; i < 2*maxScenarioRuntimeMentionNeedles; i++ {
		needles = append(needles, "absent-needle-"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	needles = append(needles, "APEX_RUNTIME_OVERRIDE_ROOT_AAA")
	if got := ids(needles...); len(got) != 2 || got[0] != "scn-group" || got[1] != "scn-root" {
		t.Fatalf("chunked match = %v, want [scn-group scn-root]", got)
	}
	if got := ids("", "  "); len(got) != 0 {
		t.Fatalf("blank needles matched %v", got)
	}
}
