package storage

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/runcontract"
)

// statusRegistryFiles are the only non-test storage sources allowed to spell a
// status list.
var statusRegistryFiles = map[string]bool{"status_registry.go": true}

// sqlLiteralInList matches an IN or NOT IN list made only of quoted literals.
var sqlLiteralInList = regexp.MustCompile(`(?i)\bIN\s*\(\s*('[^']*'(?:\s*,\s*'[^']*')*)\s*\)`)

var sqlQuotedLiteral = regexp.MustCompile(`'([^']*)'`)

// knownStatusWords is every value of every registered set, plus run statuses
// no set uses yet, lower-cased. A literal list containing any of them is a
// status list.
func knownStatusWords() map[string]bool {
	words := map[string]bool{}
	for _, set := range runcontract.RegisteredRunStatusSets() {
		for _, value := range set.Values() {
			words[strings.ToLower(value)] = true
		}
	}
	for _, set := range registeredStorageStateSets() {
		for _, value := range set.Values() {
			words[strings.ToLower(value)] = true
		}
	}
	for _, value := range []string{"RAMPING_DOWN", "CREATED", "COMPLETED", "CANCELLED", "EXPIRED"} {
		words[strings.ToLower(value)] = true
	}
	return words
}

// isSchemaDDL reports whether a literal is a schema statement. DDL CHECK
// constraints and partial index predicates spell their value lists in the
// fingerprinted schema text; the one predicate queries must match is pinned
// by TestManagementPollRetentionMatchesItsPartialIndex.
func isSchemaDDL(text string) bool {
	upper := strings.ToUpper(strings.TrimSpace(text))
	return strings.HasPrefix(upper, "CREATE ") || strings.HasPrefix(upper, "ALTER TABLE ")
}

// literalStatusLists reports every SQL literal IN list in a Go source file that
// contains a known status word. Every string literal is scanned, since this
// package appends predicate fragments to base queries. src may be nil (read
// from disk) or source text.
func literalStatusLists(filename string, src any, words map[string]bool) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, err
	}
	var findings []string
	ast.Inspect(file, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		text, err := strconv.Unquote(literal.Value)
		if err != nil || isSchemaDDL(text) {
			return true
		}
		for _, match := range sqlLiteralInList.FindAllStringSubmatch(text, -1) {
			for _, quoted := range sqlQuotedLiteral.FindAllStringSubmatch(match[1], -1) {
				if words[strings.ToLower(strings.TrimSpace(quoted[1]))] {
					findings = append(findings, fmt.Sprintf("%s:%d: %s", filename, fset.Position(literal.Pos()).Line, strings.Join(strings.Fields(match[0]), " ")))
					break
				}
			}
		}
		return true
	})
	return findings, nil
}

// TestStatusSetsComeFromTheRegistry keeps status lists in one place: SQL in
// this package takes them from pkg/runcontract or status_registry.go through
// sqlIn, never as a literal list.
func TestStatusSetsComeFromTheRegistry(t *testing.T) {
	words := knownStatusWords()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	scanned := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || statusRegistryFiles[name] {
			continue
		}
		findings, err := literalStatusLists(name, nil, words)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		scanned++
		for _, finding := range findings {
			t.Errorf("%s — literal status list; register the set (pkg/runcontract for run statuses, status_registry.go otherwise) and bind it with sqlIn", finding)
		}
	}
	if scanned == 0 {
		t.Fatal("scanned no storage sources — the package scan regressed")
	}
}

// TestStatusListDetectorFlagsTheShapesItIsMeantTo is the positive control for
// the guard: the real sources are clean, so without it the guard could stop
// detecting anything unnoticed.
func TestStatusListDetectorFlagsTheShapesItIsMeantTo(t *testing.T) {
	const unsafe = "package storage\n\n" +
		"func unsafe(s *SQLiteStore, q string) {\n" +
		"	_, _ = s.db.Query(`SELECT id FROM tests WHERE status IN ('COMPLETE','FAILED','ABORTED')`)\n" +
		"	_, _ = s.db.Query(`SELECT id FROM tests WHERE UPPER(TRIM(status)) NOT IN\n\t\t('running', 'paused')`)\n" +
		"	q += \" AND state IN ( 'preparing' , 'ready' )\"\n" +
		"	_, _ = s.db.Query(`SELECT 1 FROM x WHERE s IN ('COMPLETED','other')`)\n" +
		"}\n"
	findings, err := literalStatusLists("unsafe.go", unsafe, knownStatusWords())
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 4 {
		t.Fatalf("detector found %d literal status lists, want 4: %v", len(findings), findings)
	}

	const safe = "package storage\n\n" +
		"func safe(s *SQLiteStore) {\n" +
		"	_, _ = s.db.Query(`SELECT id FROM tests WHERE status IN `+terminalRunStatusIn, terminalRunStatusArgs...)\n" +
		"	_, _ = s.db.Query(`SELECT id FROM t WHERE TRIM(x) IN ('', 'null') AND kind IN ('attempt','upload-writer')`)\n" +
		"	_, _ = s.db.Exec(`CREATE TABLE t (state TEXT CHECK (state IN ('pending', 'complete')))`)\n" +
		"}\n"
	findings, err = literalStatusLists("safe.go", safe, knownStatusWords())
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("detector flagged non-status lists: %v", findings)
	}
}

func TestStorageStateSetsAreWellFormed(t *testing.T) {
	names := map[string]bool{}
	for _, set := range runcontract.RegisteredRunStatusSets() {
		names[set.Name()] = true
	}
	for _, set := range registeredStorageStateSets() {
		if set.Name() == "" || names[set.Name()] {
			t.Fatalf("state set name %q is empty or duplicated", set.Name())
		}
		names[set.Name()] = true
		seen := map[string]bool{}
		for _, value := range set.Values() {
			if !sqlLiteralStateWord.MatchString(value) || seen[value] {
				t.Fatalf("state set %s value %q is malformed or repeated", set.Name(), value)
			}
			seen[value] = true
		}
	}
}

func TestSQLInRendersPlaceholdersAndArgs(t *testing.T) {
	list, args := sqlIn(runcontract.TerminalRunStatuses)
	if list != "(?, ?, ?)" {
		t.Fatalf("sqlIn list = %q", list)
	}
	if fmt.Sprint(args) != "[COMPLETE FAILED ABORTED]" {
		t.Fatalf("sqlIn args = %v", args)
	}
	if got := rewriteSQL("SELECT 1 FROM tests WHERE id = ? AND status IN "+list, storeDialectPostgres); got != "SELECT 1 FROM tests WHERE id = $1 AND status IN ($2, $3, $4)" {
		t.Fatalf("postgres rewrite = %q", got)
	}
	if got := sqlLiteralIn(managementPollRetainableStates); got != "('accepted','abandoned')" {
		t.Fatalf("sqlLiteralIn = %q", got)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("sqlLiteralIn accepted a value that is not a bare word")
		}
	}()
	sqlLiteralIn(newStateSet("bad", "x' OR '1'='1"))
}

// TestManagementPollRetentionMatchesItsPartialIndex keeps the retention queries
// able to use idx_monitor_polls_retention: its predicate must be the literal
// list the queries render.
func TestManagementPollRetentionMatchesItsPartialIndex(t *testing.T) {
	for _, index := range schemaIndexes {
		if index.name != "idx_monitor_polls_retention" {
			continue
		}
		if want := "WHERE state IN " + managementPollRetainableLiteralIn; !strings.HasSuffix(index.query, want) {
			t.Fatalf("idx_monitor_polls_retention = %q, want a predicate ending %q", index.query, want)
		}
		if !strings.Contains(managementPollRetentionEligible, "p.state IN "+managementPollRetainableLiteralIn) {
			t.Fatal("managementPollRetentionEligible no longer renders the retainable states as literals")
		}
		return
	}
	t.Fatal("idx_monitor_polls_retention is not in schemaIndexes")
}
