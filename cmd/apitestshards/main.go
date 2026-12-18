// Command apitestshards plans compiles of a slice of pkg/api's tests.
//
// Compiling pkg/api together with all of its internal tests peaks near 20 GB
// of compiler memory, above a 16 GB GitHub-hosted runner. A test binary only
// needs the test files that define the tests it runs plus every test file
// those use (helpers, fixtures, types and their methods), so this command
// selects tests, splits them into compile groups and, for each group, writes a
// `go test -overlay` file that deletes every other test file from the build,
// and the list of tests the group runs. Every selected test is in exactly one
// group. Nothing in the tree changes: a plain `go test ./pkg/api` still builds
// and runs everything, and there is nothing to regenerate.
//
//	apitestshards -out DIR [-run REGEXP | -lint] [-groups N | -max-bytes B]
//
// writes DIR/group-G.overlay.json and DIR/group-G.tests (one test per line)
// for G = 1..n and prints a line per group. -run selects tests whose name
// matches REGEXP (go test -run's syntax for top-level tests; subtest patterns
// are refused). The plan covers every test file whatever its build
// constraints, which the compiler still applies: a test the run's tags or
// platform exclude is listed but not compiled, so -race or -tags runs need no
// different plan. -groups N asks for at least N groups (fewer only when
// fewer test files hold selected tests); the plan adds groups until each one's test source
// stays within -max-bytes.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// defaultMaxBytes is the test source of one group. Groups of about 8.6 MB
// compiled in 8.7-12.9 GB (go1.26.12, darwin/arm64, 12/14), against 18-22 GB
// for all 24.8 MB at once.
const defaultMaxBytes = 8_700_000

func main() {
	dir := flag.String("dir", "pkg/api", "package directory")
	out := flag.String("out", "", "directory for the plan (required)")
	lint := flag.Bool("lint", false, "include every internal test file, even without a Test function")
	run := flag.String("run", "", "select tests matching this regexp (default: all)")
	groups := flag.Int("groups", 0, "split into at least this many groups")
	maxBytes := flag.Int64("max-bytes", defaultMaxBytes, "largest test source of a group, in bytes")
	flag.Parse()
	if *out == "" || flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: apitestshards -out DIR [-run REGEXP | -lint] [-groups N | -max-bytes B]")
		os.Exit(2)
	}
	p, err := makePlan(*dir, *run, *groups, *maxBytes, *lint)
	if err == nil {
		err = p.write(*out)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "apitestshards:", err)
		os.Exit(1)
	}
	for i, g := range p.groups {
		fmt.Printf("group %d: %d tests, %d of %d test files, %.1f MB of test source\n", i+1, len(g.tests), len(g.files), len(p.files), float64(g.bytes)/1e6)
	}
}

type testFile struct {
	name     string
	path     string
	size     int64
	file     *ast.File
	decls    []string
	tests    []string
	everyone bool // init, TestMain or a side-effecting blank var: every group compiles it
}

type group struct {
	tests       []string
	files       map[string]bool
	bytes       int64
	largestUnit int64 // cost of the group's largest unit on its own
}

type plan struct {
	files  []*testFile
	groups []*group
}

func makePlan(dir, run string, groups int, maxBytes int64, lint bool) (*plan, error) {
	if lint && run != "" {
		return nil, fmt.Errorf("-lint cannot filter tests with -run")
	}
	if groups < 0 {
		return nil, fmt.Errorf("-groups must not be negative")
	}
	if strings.Contains(run, "/") {
		return nil, fmt.Errorf("-run does not support subtest patterns")
	}
	var selector *regexp.Regexp
	if run != "" {
		var err error
		if selector, err = regexp.Compile(run); err != nil {
			return nil, fmt.Errorf("-run: %w", err)
		}
	}
	files, err := loadTestFiles(dir)
	if err != nil {
		return nil, err
	}
	deps := dependencies(files)
	byName := map[string]*testFile{}
	for _, f := range files {
		byName[f.name] = f
	}
	shared := map[string]bool{}
	for _, f := range files {
		if f.everyone {
			closure(f.name, deps, shared)
		}
	}
	var sharedBytes int64
	for name := range shared {
		sharedBytes += byName[name].size
	}

	// A unit is one file's selected tests and the files they need; cost is
	// the test source of a group holding only it.
	type unit struct {
		file  string
		tests []string
		need  map[string]bool
		size  int64
		cost  int64
	}
	var units []unit
	for _, f := range files {
		var tests []string
		for _, name := range f.tests {
			if selector == nil || selector.MatchString(name) {
				tests = append(tests, name)
			}
		}
		if len(tests) == 0 && !lint {
			continue
		}
		need := map[string]bool{}
		closure(f.name, deps, need)
		var size int64
		for name := range need {
			size += byName[name].size
		}
		cost := sharedBytes
		for name := range need {
			if !shared[name] {
				cost += byName[name].size
			}
		}
		units = append(units, unit{f.name, tests, need, size, cost})
	}
	sort.SliceStable(units, func(i, j int) bool { return units[i].size > units[j].size })

	// -groups is a floor. No group can be smaller than its largest unit, so
	// a unit over the cap is warned about, and a group may exceed the cap
	// only by holding such a unit, never past that unit's own size.
	for _, u := range units {
		if u.cost > maxBytes {
			fmt.Fprintf(os.Stderr, "apitestshards: warning: %s needs %.1f MB of test source, over the %.1f MB cap; its group will be larger\n", u.file, float64(u.cost)/1e6, float64(maxBytes)/1e6)
		}
	}
	// One pass, largest unit first (by all the files it needs, shared ones
	// included): each goes to the group whose source
	// would be smallest afterwards among those it fits, so the largest
	// compile stays small; a unit that fits nowhere opens a group.
	newGroup := func() *group {
		g := &group{files: map[string]bool{}, bytes: sharedBytes, largestUnit: sharedBytes}
		for name := range shared {
			g.files[name] = true
		}
		return g
	}
	var result []*group
	if len(units) > 0 {
		for range min(max(groups, 1), len(units)) {
			result = append(result, newGroup())
		}
	}
	for _, u := range units {
		best, bestBytes := -1, int64(0)
		for i, g := range result {
			b := g.bytes
			for name := range u.need {
				if !g.files[name] {
					b += byName[name].size
				}
			}
			if b > max(maxBytes, u.cost, g.largestUnit) {
				continue
			}
			if best < 0 || b < bestBytes || (b == bestBytes && len(g.tests) < len(result[best].tests)) {
				best, bestBytes = i, b
			}
		}
		if best < 0 {
			result = append(result, newGroup())
			best = len(result) - 1
			bestBytes = u.cost
		}
		g := result[best]
		for name := range u.need {
			g.files[name] = true
		}
		g.bytes = bestBytes
		g.largestUnit = max(g.largestUnit, u.cost)
		g.tests = append(g.tests, u.tests...)
	}
	kept := result[:0]
	for _, g := range result {
		if len(g.tests) > 0 || (lint && len(g.files) > 0) {
			sort.Strings(g.tests)
			kept = append(kept, g)
		}
	}
	return &plan{files: files, groups: kept}, nil
}

func (p *plan) write(out string) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for i, g := range p.groups {
		replace := map[string]string{}
		for _, f := range p.files {
			if g.files[f.name] {
				continue
			}
			abs, err := filepath.Abs(f.path)
			if err != nil {
				return err
			}
			// An empty replacement deletes the file from the build.
			replace[abs] = ""
		}
		overlay, err := json.MarshalIndent(map[string]any{"Replace": replace}, "", " ")
		if err != nil {
			return err
		}
		prefix := filepath.Join(out, "group-"+strconv.Itoa(i+1))
		if err := os.WriteFile(prefix+".overlay.json", overlay, 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(prefix+".tests", []byte(strings.Join(g.tests, "\n")+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// loadTestFiles parses every internal test file of the package in dir,
// whatever its build constraints. Files of another package (`//go:build
// ignore` programs) are skipped; an external test package is refused, since
// the plan cannot place it.
func loadTestFiles(dir string) ([]*testFile, error) {
	pkg, err := build.ImportDir(dir, 0)
	if err != nil {
		return nil, err
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var files []*testFile
	for _, path := range paths {
		name := filepath.Base(path)
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		parsed, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			return nil, err
		}
		switch parsed.Name.Name {
		case pkg.Name:
		case pkg.Name + "_test":
			return nil, fmt.Errorf("%s: external test packages are not planned", path)
		default:
			continue
		}
		f := &testFile{name: name, path: path, size: int64(len(src)), file: parsed}
		flagName := flagImportName(parsed)
		for _, decl := range parsed.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv != nil {
					continue
				}
				switch name := d.Name.Name; {
				case name == "init" || name == "TestMain":
					f.everyone = true
				default:
					f.decls = append(f.decls, name)
					if isTestFunc(name) {
						f.tests = append(f.tests, name)
					}
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						f.decls = append(f.decls, s.Name.Name)
					case *ast.ValueSpec:
						for _, n := range s.Names {
							if n.Name == "_" {
								// `var _ T = (*x)(nil)` and `var _ = pkg.Name` are
								// compile-time checks. Only an untyped blank whose
								// value calls something may run for its effect.
								if s.Type == nil && containsCall(s.Values) {
									f.everyone = true
								}
								continue
							}
							// A test flag must be defined in every binary, or
							// passing it to a run of several groups fails.
							if definesFlag(s.Values, flagName) {
								f.everyone = true
							}
							f.decls = append(f.decls, n.Name)
						}
					}
				}
			}
		}
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })
	return files, nil
}

// isTestFunc reports whether go test treats name as a test, benchmark,
// example or fuzz target: the prefix followed by nothing or by a character
// that is not a lower-case letter.
func isTestFunc(name string) bool {
	for _, prefix := range []string{"Test", "Benchmark", "Example", "Fuzz"} {
		rest, ok := strings.CutPrefix(name, prefix)
		if !ok {
			continue
		}
		if rest == "" || rest[0] < 'a' || rest[0] > 'z' {
			return true
		}
	}
	return false
}

// dependencies maps each file to the test files it needs. An identifier that
// names another test file's top-level declaration is a dependency; shadowed
// locals or fields reusing such a name only over-include. A name declared in
// several files (variants under exclusive constraints) needs all of them. A
// file that declares methods on another file's type is tied to it both ways,
// so a user of the type has its methods. Methods a test file adds to a
// production type are reached through selectors, by method name.
func dependencies(files []*testFile) map[string]map[string]bool {
	owner := map[string][]string{}
	for _, f := range files {
		for _, d := range f.decls {
			owner[d] = append(owner[d], f.name)
		}
	}
	methodFiles := map[string]map[string]bool{}
	for _, f := range files {
		for _, decl := range f.file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || receiverIsTestType(fd, owner) {
				continue
			}
			if methodFiles[fd.Name.Name] == nil {
				methodFiles[fd.Name.Name] = map[string]bool{}
			}
			methodFiles[fd.Name.Name][f.name] = true
		}
	}
	deps := map[string]map[string]bool{}
	add := func(from, to string) {
		if from == to {
			return
		}
		if deps[from] == nil {
			deps[from] = map[string]bool{}
		}
		deps[from][to] = true
	}
	for _, f := range files {
		ast.Inspect(f.file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.Ident:
				for _, o := range owner[x.Name] {
					add(f.name, o)
				}
			case *ast.SelectorExpr:
				for o := range methodFiles[x.Sel.Name] {
					add(f.name, o)
				}
			}
			return true
		})
		for _, decl := range f.file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Recv == nil {
				continue
			}
			for _, o := range owner[receiverType(fd)] {
				add(f.name, o)
				add(o, f.name)
			}
		}
	}
	return deps
}

func closure(start string, deps map[string]map[string]bool, into map[string]bool) {
	stack := []string{start}
	for len(stack) > 0 {
		name := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if into[name] {
			continue
		}
		into[name] = true
		for dep := range deps[name] {
			stack = append(stack, dep)
		}
	}
}

// receiverIsTestType reports whether fd's receiver is a type declared in a
// test file; those methods follow their type's file instead.
func receiverIsTestType(fd *ast.FuncDecl, owner map[string][]string) bool {
	_, ok := owner[receiverType(fd)]
	return ok
}

// receiverType is the name of fd's receiver base type: T for `(x *T[P])`.
// The receiver variable and type parameters are not types of the package.
func receiverType(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return ""
	}
	expr := fd.Recv.List[0].Type
	for {
		switch x := expr.(type) {
		case *ast.StarExpr:
			expr = x.X
		case *ast.ParenExpr:
			expr = x.X
		case *ast.IndexExpr:
			expr = x.X
		case *ast.IndexListExpr:
			expr = x.X
		case *ast.Ident:
			return x.Name
		default:
			return ""
		}
	}
}

func containsCall(values []ast.Expr) bool {
	found := false
	for _, v := range values {
		ast.Inspect(v, func(n ast.Node) bool {
			if _, ok := n.(*ast.CallExpr); ok {
				found = true
			}
			return !found
		})
	}
	return found
}

// definesFlag reports whether values call into the flag package under its
// local name in this file (flag.Bool, flag.CommandLine.Bool, goflag.Bool, ...).
func definesFlag(values []ast.Expr, flagName string) bool {
	if flagName == "" {
		return false
	}
	found := false
	for _, v := range values {
		ast.Inspect(v, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				expr := call.Fun
				for {
					sel, ok := expr.(*ast.SelectorExpr)
					if !ok {
						break
					}
					expr = sel.X
				}
				if id, ok := expr.(*ast.Ident); ok && id.Name == flagName {
					found = true
				}
			}
			return !found
		})
	}
	return found
}

// flagImportName is the local name of the flag package in f, or "".
func flagImportName(f *ast.File) string {
	for _, imp := range f.Imports {
		if imp.Path.Value != `"flag"` {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name == "_" || imp.Name.Name == "." {
				return ""
			}
			return imp.Name.Name
		}
		return "flag"
	}
	return ""
}
