package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Every pkg/api test lands in exactly one group, so the CI lanes together run
// each test once, and the largest group stays near the budget it was
// measured at.
func TestPkgAPIPlanRunsEveryTestOnce(t *testing.T) {
	dir := filepath.Join("..", "..", "pkg", "api")
	files, err := loadTestFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{}
	for _, f := range files {
		for _, name := range f.tests {
			want[name]++
		}
	}
	for _, tc := range []struct {
		name   string
		run    string
		groups int
	}{
		{"all tests in eight groups", "", 8},
		{"a selection in as few groups as fit", "HAR|BrowserReplay", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := makePlan(dir, tc.run, tc.groups, defaultMaxBytes, false)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]int{}
			for _, g := range p.groups {
				for _, name := range g.tests {
					got[name]++
				}
				if tc.groups > 0 && g.bytes > defaultMaxBytes*11/10 {
					t.Errorf("a group has %d bytes of test source, over the %d it was measured at", g.bytes, defaultMaxBytes)
				}
			}
			for name, n := range want {
				if tc.run != "" && !strings.Contains(name, "HAR") && !strings.Contains(name, "BrowserReplay") {
					continue
				}
				// A name declared in two exclusive variants is listed once per file.
				if got[name] != n {
					t.Errorf("%s is in %d groups, want %d", name, got[name], n)
				}
			}
			if tc.run == "" && len(got) != len(want) {
				t.Errorf("plan lists %d tests, the package has %d", len(got), len(want))
			}
		})
	}
}

// A group compiles each of its files with everything they use: helpers by
// name, methods on a test type, methods a test file adds to a production type,
// and every variant of a name declared under exclusive constraints. Files with
// TestMain compile in every group, a typed blank var does not force that, and
// files of another package are not planned.
func TestPlanKeepsEachTestWithItsDependencies(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"api.go":              "package api\n\ntype Runner struct{}\n",
		"main_test.go":        "package api\n\nimport \"testing\"\n\nfunc TestMain(m *testing.M) { m.Run() }\n",
		"helper_test.go":      "package api\n\nfunc sharedHelper() int { return 1 }\n",
		"fake_test.go":        "package api\n\ntype fakeStore struct{}\n",
		"fake_more_test.go":   "package api\n\nfunc (fakeStore) Extra() int { return 2 }\n",
		"hook_test.go":        "package api\n\nfunc (r *Runner) hookForTest() {}\n",
		"race_on_test.go":     "//go:build race\n\npackage api\n\nconst raceOn = true\n",
		"race_off_test.go":    "//go:build !race\n\npackage api\n\nconst raceOn = false\n",
		"uses_all_test.go":    "package api\n\nimport \"testing\"\n\nfunc TestUsesAll(t *testing.T) { _ = sharedHelper(); var f fakeStore; _ = f.Extra(); (&Runner{}).hookForTest(); _ = raceOn }\n",
		"alone_a_test.go":     "package api\n\nimport \"testing\"\n\nfunc TestAloneA(t *testing.T) { padding() }\n\nfunc padding() {\n" + strings.Repeat("\t_ = 1\n", 400) + "}\n",
		"alone_b_test.go":     "package api\n\nimport \"testing\"\n\nfunc TestAloneB(t *testing.T) {}\nfunc Testlowercase(t *testing.T) {}\nfunc BenchmarkB(b *testing.B) {}\n",
		"typed_blank_test.go": "package api\n\nimport (\n\t\"io\"\n\t\"testing\"\n)\n\ntype closer struct{}\n\nfunc (closer) Close() error { return nil }\n\nvar _ io.Closer = closer{}\n\nfunc TestCloser(t *testing.T) {}\n",
		"ignored_test.go":     "//go:build ignore\n\npackage main\n\nfunc TestIgnored() {}\n",
		"flags_test.go":       "package api\n\nimport \"flag\"\n\nvar update = flag.Bool(\"update\", false, \"rewrite fixtures\")\n",
		"goflags_test.go":     "package api\n\nimport goflag \"flag\"\n\nvar refresh = goflag.CommandLine.Bool(\"refresh\", false, \"refresh\")\n",
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := makePlan(dir, "", 3, defaultMaxBytes, false)
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := p.write(out); err != nil {
		t.Fatal(err)
	}
	type written struct {
		tests   []string
		deleted map[string]bool
	}
	var groups []written
	for i := 1; ; i++ {
		prefix := filepath.Join(out, "group-"+strconv.Itoa(i))
		raw, err := os.ReadFile(prefix + ".overlay.json")
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var overlay struct{ Replace map[string]string }
		if err := json.Unmarshal(raw, &overlay); err != nil {
			t.Fatal(err)
		}
		w := written{deleted: map[string]bool{}}
		for path, replacement := range overlay.Replace {
			if replacement != "" {
				t.Errorf("overlay replaces %s with %q; it should only delete", path, replacement)
			}
			w.deleted[filepath.Base(path)] = true
		}
		tests, err := os.ReadFile(prefix + ".tests")
		if err != nil {
			t.Fatal(err)
		}
		w.tests = strings.Fields(string(tests))
		groups = append(groups, w)
	}
	if len(groups) != 3 {
		t.Fatalf("plan wrote %d groups, want 3", len(groups))
	}
	var all []string
	for _, g := range groups {
		all = append(all, g.tests...)
		for _, name := range g.tests {
			if name == "TestUsesAll" {
				for _, dep := range []string{"helper_test.go", "fake_test.go", "fake_more_test.go", "hook_test.go", "race_on_test.go", "race_off_test.go", "uses_all_test.go"} {
					if g.deleted[dep] {
						t.Errorf("the group running TestUsesAll deletes %s, which it needs", dep)
					}
				}
			}
		}
		if g.deleted["flags_test.go"] || g.deleted["goflags_test.go"] {
			t.Errorf("a group deletes flags_test.go; a test flag must be defined in every binary")
		}
		if g.deleted["main_test.go"] {
			t.Errorf("a group deletes main_test.go; TestMain must build in every group")
		}
		if g.deleted["api.go"] || g.deleted["ignored_test.go"] {
			t.Errorf("an overlay deletes a non-test or unplanned file: %v", g.deleted)
		}
	}
	deletedTypedBlank := false
	for _, g := range groups {
		deletedTypedBlank = deletedTypedBlank || g.deleted["typed_blank_test.go"]
	}
	if !deletedTypedBlank {
		t.Errorf("typed_blank_test.go is in every group; a typed blank var is a compile-time check")
	}
	sort.Strings(all)
	if want := "BenchmarkB TestAloneA TestAloneB TestCloser TestUsesAll"; strings.Join(all, " ") != want {
		t.Errorf("groups run %v, want %s", all, want)
	}

	// A selection that fits one budget compiles once.
	p, err = makePlan(dir, "Alone", 0, defaultMaxBytes, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.groups) != 1 || strings.Join(p.groups[0].tests, " ") != "TestAloneA TestAloneB" {
		t.Fatalf("selection planned %d groups %v, want one with TestAloneA TestAloneB", len(p.groups), p.groups)
	}
	// One over budget splits.
	p, err = makePlan(dir, "Alone", 0, 2000, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.groups) != 2 {
		t.Fatalf("selection over budget planned %d groups, want 2", len(p.groups))
	}
	// A cap no unit can meet ends with each group no larger than its own
	// largest unit, instead of splitting forever.
	p, err = makePlan(dir, "", 1, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.groups) == 0 || len(p.groups) > 5 {
		t.Fatalf("an unreachable cap planned %d groups, want 1 to 5", len(p.groups))
	}
	for _, g := range p.groups {
		if g.bytes > g.largestUnit {
			t.Errorf("group %v has %d bytes, over its largest unit's %d", g.tests, g.bytes, g.largestUnit)
		}
	}
	// One oversized unit does not let the other groups grow past the cap.
	big := strings.Repeat("\t_ = 1\n", 3000)
	if err := os.WriteFile(filepath.Join(dir, "big_test.go"), []byte("package api\n\nimport \"testing\"\n\nfunc TestBig(t *testing.T) {\n"+big+"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err = makePlan(dir, "", 1, 3000, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range p.groups {
		holdsBig := false
		for _, name := range g.tests {
			holdsBig = holdsBig || name == "TestBig"
		}
		if !holdsBig && g.bytes > max(3000, g.largestUnit) {
			t.Errorf("group %v has %d bytes, over the 3000 cap and its own largest unit", g.tests, g.bytes)
		}
		if holdsBig && g.bytes > g.largestUnit {
			t.Errorf("the oversized test's group %v has %d bytes, more than the test needs on its own (%d)", g.tests, g.bytes, g.largestUnit)
		}
	}
	if _, err := makePlan(dir, "TestUsesAll/sub", 0, defaultMaxBytes, false); err == nil {
		t.Fatal("a subtest pattern should be refused")
	}
}

// Many units over the cap, each with its own dependency, plan in one pass:
// every unit opens or joins a group it fits, with no search over group counts.
func TestPlanWithManyOversizedUnitsIsBounded(t *testing.T) {
	dir := t.TempDir()
	for i := range 300 {
		helper := fmt.Sprintf("package api\n\nfunc helper%d() {\n%s}\n", i, strings.Repeat("\t_ = 1\n", 50))
		test := fmt.Sprintf("package api\n\nimport \"testing\"\n\nfunc TestUnit%d(t *testing.T) { helper%d() }\n", i, i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("helper%d_test.go", i)), []byte(helper), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("unit%d_test.go", i)), []byte(test), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	p, err := makePlan(dir, "", 4, 100, false)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("planning 300 oversized units took %s", elapsed)
	}
	if len(p.groups) != 300 {
		t.Fatalf("300 units with distinct dependencies over the cap planned %d groups, want 300", len(p.groups))
	}
	sizes := map[string]int64{}
	for _, f := range p.files {
		sizes[f.name] = f.size
	}
	for _, g := range p.groups {
		var actual int64
		for name := range g.files {
			actual += sizes[name]
		}
		if actual != g.bytes || g.bytes > g.largestUnit {
			t.Errorf("group %v has %d bytes of files (tracked %d), over its largest unit's %d", g.tests, actual, g.bytes, g.largestUnit)
		}
	}
}

func TestLintPlanIncludesStandaloneFiles(t *testing.T) {
	dir := t.TempDir()
	for name, src := range map[string]string{
		"helper_test.go":  "package api\nfunc helper() {}",
		"example_test.go": "package api\nfunc Example() { helper() }",
		"empty_test.go":   "package api",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := makePlan(dir, "TestOne", 0, defaultMaxBytes, true); err == nil {
		t.Fatal("lint accepted a test filter")
	}
	p, err := makePlan(dir, "", 2, defaultMaxBytes, true)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, g := range p.groups {
		if g.files["example_test.go"] && !g.files["helper_test.go"] {
			t.Fatal("example missing its helper")
		}
		for name := range g.files {
			seen[name] = true
		}
	}
	if len(seen) != 3 {
		t.Fatalf("lint files = %v", seen)
	}
}
