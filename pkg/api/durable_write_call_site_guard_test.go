package api

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

// testStoreWriteCallSitesOffLock lists the tr.testStore write call sites that are
// deliberately NOT published to the panic backstop's in-flight gauge, each with
// the reason it cannot be running with tr.mu write-locked. Everything else must
// go through trackDurableWrite.
//
// tr.mu is a sync.RWMutex and is not reentrant, so "the function takes tr.mu
// itself" is a proof that no caller can be holding the write lock across it.
//
// Keys are "<function>/<StoreMethod>".
var testStoreWriteCallSitesOffLock = map[string]string{
	"saveManagedTestRecordSnapshot/SaveTestWithRunMonitors":                                                                "same snapshot path: callers wrap the whole projection and atomic monitor write in trackDurableWrite",
	"saveManagedTestStartSnapshot/SaveTest":                                                                                "persistManagedTestStartOutsideLockLocked releases tr.mu around this call (testexecution.go)",
	"saveManagedTestStartSnapshot/SaveTestStartIfExecutionLeaseHeldAndNoDeploymentLease":                                   "same start path: tr.mu is released across the durable start transition",
	"saveManagedTestStartSnapshot/SaveTestStartWithGrantAcceptance":                                                        "same start path: tr.mu is released across the durable grant-acceptance start transition",
	"saveManagedTestStartSnapshot/SaveTestStartInlineShakeoutLaunch":                                                       "same start path: tr.mu is released across the durable inline-shakeout launch transition",
	"saveManagedTestStartSnapshot/SaveTestStartIfNoDeploymentLease":                                                        "same start path: tr.mu is released across the durable start transition",
	"endExecutionPlanStagedTestWithTermAndOrigin/UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeld":            "the function takes tr.mu.RLock itself, so no caller can hold the write lock",
	"endExecutionPlanStagedTestWithTermAndOrigin/UpdateTestStatusIfActiveAndMaterializationKeyAndLeaseTermHeldWithSummary": "the function takes tr.mu.RLock itself, so no caller can hold the write lock",
	"endExecutionPlanStagedTestWithTermAndOrigin/UpdateTestStatusIfActiveAndMaterializationKey":                            "the function takes tr.mu.RLock itself, so no caller can hold the write lock",
	"endExecutionPlanStagedTestWithTermAndOrigin/UpdateTestStatusIfActiveAndMaterializationKeyWithSummary":                 "the function takes tr.mu.RLock itself, so no caller can hold the write lock",
	"captureImportedDashboardSnapshotAttempt/SaveGrafanaDashboardSnapshot":                                                 "runs on the archive-finalization outbox worker under a context deadline, never under tr.mu",
	"persistManagedTestRuntimeRepair/RepairTestRuntimeSnapshotIfLeaseHeld":                                                 "runtime hydration; every caller runs it outside tr.mu (see the comment in bindCapacityTimeslot)",
	"persistManagedTestRuntimeRepair/RepairTestRuntimeSnapshot":                                                            "runtime hydration; every caller runs it outside tr.mu",
	"saveManagedTestRecordSnapshot/SaveTestIfLeaseHeld":                                                                    "only reached through saveManagedTestRecord, which wraps the whole projection-and-write in trackDurableWrite",
	"saveManagedTestRecordSnapshot/SaveTest":                                                                               "only reached through saveManagedTestRecord, which wraps the whole projection-and-write in trackDurableWrite",
	"persistManagedTestShakeoutTransition/TransitionTestFromShakeout":                                                      "the shakeout callback releases tr.mu across this write (testexecution.go)",
	"persistInitialArchiveProvenance/SaveTestInitialProvenanceIfLeaseHeld":                                                 "the function releases tr.mu before issuing the write",
	"persistInitialArchiveProvenance/SaveTestInitialProvenance":                                                            "the function releases tr.mu before issuing the write",
	"persistStoredTestStatusWithSummary/UpdateTestStatusIfActiveAndLeaseHeld":                                              "persistStoredTestStatusWithSummary increments durableWritesInFlight directly for its whole body",
	"persistStoredTestStatusWithSummary/UpdateTestStatusIfActiveAndLeaseHeldWithSummary":                                   "persistStoredTestStatusWithSummary increments durableWritesInFlight directly for its whole body",
	"persistStoredTestStatusWithSummary/UpdateTestStatusIfActive":                                                          "persistStoredTestStatusWithSummary increments durableWritesInFlight directly for its whole body",
	"persistStoredTestStatusWithSummary/UpdateTestStatusIfActiveWithSummary":                                               "persistStoredTestStatusWithSummary increments durableWritesInFlight directly for its whole body",
	"persistStoredTestStatusWithSummary/UpdateTestStatus":                                                                  "persistStoredTestStatusWithSummary increments durableWritesInFlight directly for its whole body",
	"persistStoredTestStatusWithSummary/UpdateTestStatusWithSummary":                                                       "persistStoredTestStatusWithSummary increments durableWritesInFlight directly for its whole body",
	"markTestPendingLockedWithExpectedTerm/TransitionTestToPending":                                                        "explicitly unlocks tr.mu around the transition (\"storage latency must not hold tr.mu\")",
	"saveNewManagedTestRecordWithTerm/CreateTestIfAbsentIfLeaseTermHeld":                                                   "creation path; both callers release tr.mu before persisting",
	"saveNewManagedTestRecordWithTerm/CreateTestIfAbsent":                                                                  "creation path; both callers release tr.mu before persisting",
	"saveNewManagedTestRecordWithTerm/SaveTest":                                                                            "creation path; the compatibility branch serializes on compatCreateMu, not tr.mu",
	"saveNewManagedTestRecordWithTerm/CreateTestAndBindCapacityReservationIfLeaseTermHeld":                                 "creation path; both callers release tr.mu before persisting",
	"saveNewManagedTestRecordWithTerm/CreateTestAndBindCapacityReservation":                                                "creation path; both callers release tr.mu before persisting",
}

// storeReadMethodPrefixes are the accessor prefixes treated as reads. Anything
// else on the test store counts as a durable write, so a new write cannot slip
// through by not being on a list of known write names.
var storeReadMethodPrefixes = []string{
	"Get", "List", "Latest", "Count", "Load", "Find", "Has", "Exists",
	"Lookup", "Read", "Fetch", "Query", "Select", "Stream", "Resolve", "ForEach",
	"SchedulerLeaseState", "IntervalRowsPrunedAt",
}

type testStoreWriteCallSite struct {
	function string
	method   string
	position string
}

// TestEveryTestStoreWriteIsCountedOrDocumented enumerates the tr.testStore write
// call sites in this package instead of trusting the prose invariant stated on
// trackDurableWrite and durableWritesInFlight.
//
// That invariant is load-bearing for two independent mechanisms - the run-driver
// panic backstop's orphaned-lock classification and the liveness probe's cached
// answer - and it has now been broken twice by adding a store write beside an
// existing one without noticing that the caller holds tr.mu. A comment cannot
// catch the third time; this can.
func TestEveryTestStoreWriteIsCountedOrDocumented(t *testing.T) {
	fset := token.NewFileSet()
	files := parsePackageSourceFiles(t, fset)

	pkgIndex := buildPkgDeclIndex(files)

	var uncounted []testStoreWriteCallSite
	seenAllowlistKeys := map[string]bool{}
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			recvName := funcReceiverTypeName(fn)
			for _, site := range uncountedTestStoreWrites(fn, pkgIndex) {
				plainKey := fn.Name.Name + "/" + site.method
				qualifiedKey := plainKey
				if recvName != "" {
					qualifiedKey = recvName + "." + fn.Name.Name + "/" + site.method
				}
				if _, allowed := testStoreWriteCallSitesOffLock[qualifiedKey]; allowed {
					seenAllowlistKeys[qualifiedKey] = true
					continue
				}
				if recvName == "" || pkgIndex.methodNameCount[fn.Name.Name] <= 1 {
					if _, allowed := testStoreWriteCallSitesOffLock[plainKey]; allowed {
						seenAllowlistKeys[plainKey] = true
						continue
					}
				}
				displayFn := fn.Name.Name
				if recvName != "" && pkgIndex.methodNameCount[fn.Name.Name] > 1 {
					displayFn = recvName + "." + fn.Name.Name
				}
				uncounted = append(uncounted, testStoreWriteCallSite{
					function: displayFn,
					method:   site.method,
					position: fset.Position(site.pos).String(),
				})
			}
		}
	}
	if len(uncounted) > 0 {
		sort.Slice(uncounted, func(i, j int) bool { return uncounted[i].position < uncounted[j].position })
		lines := make([]string, 0, len(uncounted))
		for _, site := range uncounted {
			lines = append(lines, fmt.Sprintf("  %s: %s calls %s outside trackDurableWrite", site.position, site.function, site.method))
		}
		t.Fatalf("durable test-store writes that are invisible to durableWritesInFlight:\n%s\n\nWrap each in tr.trackDurableWrite, or - if it provably cannot run with tr.mu write-locked - add \"<function>/<Method>\" to testStoreWriteCallSitesOffLock with that reason. A write missing from the gauge makes the run-driver panic backstop re-panic a healthy controller and makes the liveness probe block until the kubelet restarts it.", strings.Join(lines, "\n"))
	}
	for key := range testStoreWriteCallSitesOffLock {
		if !seenAllowlistKeys[key] {
			t.Errorf("testStoreWriteCallSitesOffLock has a stale entry %q; no such call site exists any more", key)
		}
	}
}

// TestAllowlistedUncountedWritesStillReachTheGauge checks the two allowlist
// reasons that are mechanically checkable, so the entries cannot quietly become
// false: persistStoredTestStatusWithSummary must still increment the gauge itself, and the
// snapshot save must still be reached only from inside a trackDurableWrite.
func TestAllowlistedUncountedWritesStillReachTheGauge(t *testing.T) {
	fset := token.NewFileSet()
	files := parsePackageSourceFiles(t, fset)

	incrementsGauge := false
	snapshotCallSites := 0
	untrackedSnapshotCallSites := []string{}
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Name.Name == "persistStoredTestStatusWithSummary" {
				ast.Inspect(fn.Body, func(node ast.Node) bool {
					call, isCall := node.(*ast.CallExpr)
					if !isCall {
						return true
					}
					sel, isSel := unwrapCallFunExpr(call.Fun).(*ast.SelectorExpr)
					if !isSel || sel.Sel.Name != "Add" {
						return true
					}
					if inner, isSel := sel.X.(*ast.SelectorExpr); isSel && inner.Sel.Name == "durableWritesInFlight" {
						incrementsGauge = true
					}
					return true
				})
			}
			spans := trackDurableWriteSpans(fn)
			goSpans := collectGoStmtSpans(fn.Body)
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				call, isCall := node.(*ast.CallExpr)
				if !isCall {
					return true
				}
				sel, isSel := unwrapCallFunExpr(call.Fun).(*ast.SelectorExpr)
				if !isSel || sel.Sel.Name != "saveManagedTestRecordSnapshot" {
					return true
				}
				snapshotCallSites++
				if isSpanTracked(call.Pos(), call.End(), spans, goSpans) {
					return true
				}
				untrackedSnapshotCallSites = append(untrackedSnapshotCallSites, fset.Position(call.Pos()).String())
				return true
			})
		}
	}
	if !incrementsGauge {
		t.Error("persistStoredTestStatusWithSummary no longer increments durableWritesInFlight itself, but testStoreWriteCallSitesOffLock still exempts its store calls on that basis")
	}
	if snapshotCallSites == 0 {
		t.Error("found no saveManagedTestRecordSnapshot call sites; the allowlist entries that depend on its single tracked caller are stale")
	}
	if len(untrackedSnapshotCallSites) > 0 {
		t.Errorf("saveManagedTestRecordSnapshot is called outside trackDurableWrite at %s; its store writes are then invisible to the in-flight gauge", strings.Join(untrackedSnapshotCallSites, ", "))
	}
}

func parsePackageSourceFiles(t *testing.T, fset *token.FileSet) []*ast.File {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}
	var files []*ast.File
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, parseErr := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", name, parseErr)
		}
		files = append(files, file)
	}
	if len(files) == 0 {
		t.Fatal("parsed no package source files")
	}
	return files
}

type sourceSpan struct{ start, end token.Pos }

type foundCallSite struct {
	method string
	pos    token.Pos
}

func trackDurableWriteSpans(body ast.Node) []sourceSpan {
	var spans []sourceSpan
	ast.Inspect(body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := unwrapCallFunExpr(call.Fun).(*ast.SelectorExpr); ok && sel.Sel.Name == "trackDurableWrite" {
			spans = append(spans, sourceSpan{start: call.Pos(), end: call.End()})
		}
		return true
	})
	return spans
}

func unwrapCallFunExpr(expr ast.Expr) ast.Expr {
	for {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		default:
			return expr
		}
	}
}

func unwrapStoreExpr(expr ast.Expr) ast.Expr {
	for {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.TypeAssertExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		default:
			return expr
		}
	}
}

func isStoreDerivedExpr(expr ast.Expr, derived map[string]bool) bool {
	base := unwrapStoreExpr(expr)
	if isTestStoreSelector(base) {
		return true
	}
	if call, ok := base.(*ast.CallExpr); ok {
		if ident, isIdent := unwrapCallFunExpr(call.Fun).(*ast.Ident); isIdent && ident.Name == "append" {
			for _, arg := range call.Args {
				if isStoreDerivedExpr(arg, derived) {
					return true
				}
			}
		}
	}
	if comp, ok := base.(*ast.CompositeLit); ok {
		if _, isArr := comp.Type.(*ast.ArrayType); isArr {
			for _, elt := range comp.Elts {
				if kv, isKV := elt.(*ast.KeyValueExpr); isKV {
					elt = kv.Value
				}
				if isStoreDerivedExpr(elt, derived) {
					return true
				}
			}
		}
	}
	ident, ok := base.(*ast.Ident)
	return ok && derived[ident.Name]
}

func collectStoreDerivedIdents(body ast.Node, initialDerived map[string]bool) map[string]bool {
	derived := make(map[string]bool, len(initialDerived))
	for k, v := range initialDerived {
		derived[k] = v
	}
	for {
		added := false
		ast.Inspect(body, func(node ast.Node) bool {
			switch stmt := node.(type) {
			case *ast.AssignStmt:
				if len(stmt.Lhs) == 0 || len(stmt.Rhs) == 0 {
					return true
				}
				if len(stmt.Rhs) == 1 {
					if isStoreDerivedExpr(stmt.Rhs[0], derived) {
						if ident, ok := stmt.Lhs[0].(*ast.Ident); ok && ident.Name != "_" && !derived[ident.Name] {
							derived[ident.Name] = true
							added = true
						}
					}
					return true
				}
				for i := 0; i < len(stmt.Lhs) && i < len(stmt.Rhs); i++ {
					if isStoreDerivedExpr(stmt.Rhs[i], derived) {
						if ident, ok := stmt.Lhs[i].(*ast.Ident); ok && ident.Name != "_" && !derived[ident.Name] {
							derived[ident.Name] = true
							added = true
						}
					}
				}
			case *ast.ValueSpec:
				for i := 0; i < len(stmt.Names) && i < len(stmt.Values); i++ {
					if isStoreDerivedExpr(stmt.Values[i], derived) {
						if name := stmt.Names[i].Name; name != "_" && !derived[name] {
							derived[name] = true
							added = true
						}
					}
				}
			case *ast.RangeStmt:
				if isStoreDerivedExpr(stmt.X, derived) {
					if ident, ok := stmt.Value.(*ast.Ident); ok && ident.Name != "_" && !derived[ident.Name] {
						derived[ident.Name] = true
						added = true
					}
				}
			}
			return true
		})
		if !added {
			break
		}
	}
	return derived
}

type pkgDeclIndex struct {
	funcs           map[string]*ast.FuncDecl
	methods         map[string][]*ast.FuncDecl
	methodNameCount map[string]int
}

func funcReceiverTypeName(fn *ast.FuncDecl) string {
	if fn == nil || fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}
	expr := fn.Recv.List[0].Type
	for {
		switch t := expr.(type) {
		case *ast.StarExpr:
			expr = t.X
		case *ast.ParenExpr:
			expr = t.X
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		case *ast.Ident:
			return t.Name
		case *ast.SelectorExpr:
			return t.Sel.Name
		default:
			return ""
		}
	}
}

func funcDeclKey(fn *ast.FuncDecl) string {
	if recv := funcReceiverTypeName(fn); recv != "" {
		return recv + "." + fn.Name.Name
	}
	return fn.Name.Name
}

func buildPkgDeclIndex(files []*ast.File) *pkgDeclIndex {
	idx := &pkgDeclIndex{
		funcs:           map[string]*ast.FuncDecl{},
		methods:         map[string][]*ast.FuncDecl{},
		methodNameCount: map[string]int{},
	}
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Recv == nil {
				idx.funcs[fn.Name.Name] = fn
				continue
			}
			idx.methods[fn.Name.Name] = append(idx.methods[fn.Name.Name], fn)
			idx.methodNameCount[fn.Name.Name]++
		}
	}
	return idx
}

func collectGoStmtSpans(body ast.Node) []sourceSpan {
	var spans []sourceSpan
	ast.Inspect(body, func(node ast.Node) bool {
		if goStmt, ok := node.(*ast.GoStmt); ok {
			spans = append(spans, sourceSpan{start: goStmt.Pos(), end: goStmt.End()})
		}
		return true
	})
	return spans
}

func isSpanTracked(start, end token.Pos, tracked, goSpans []sourceSpan) bool {
	for _, wrapper := range tracked {
		if start >= wrapper.start && end <= wrapper.end {
			insideInnerGo := false
			for _, gs := range goSpans {
				if gs.start >= wrapper.start && gs.end <= wrapper.end && start >= gs.start && end <= gs.end {
					insideInnerGo = true
					break
				}
			}
			if !insideInnerGo {
				return true
			}
		}
	}
	return false
}

func uncountedWritesWithDerived(body ast.Node, initialDerived map[string]bool, pkgIndex *pkgDeclIndex, active map[string]bool) []foundCallSite {
	tracked := trackDurableWriteSpans(body)
	goSpans := collectGoStmtSpans(body)
	derived := collectStoreDerivedIdents(body, initialDerived)
	isPosTracked := func(start, end token.Pos) bool {
		return isSpanTracked(start, end, tracked, goSpans)
	}

	var found []foundCallSite
	callSelectors := make(map[*ast.SelectorExpr]bool)
	ast.Inspect(body, func(node ast.Node) bool {
		if sel, ok := node.(*ast.SelectorExpr); ok {
			if isPosTracked(sel.Pos(), sel.End()) || callSelectors[sel] {
				return true
			}
			if isStoreDerivedExpr(sel.X, derived) && !isStoreReadMethod(sel.Sel.Name) {
				found = append(found, foundCallSite{method: sel.Sel.Name, pos: sel.Pos()})
			}
			return true
		}
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		callFun := unwrapCallFunExpr(call.Fun)
		if sel, ok := callFun.(*ast.SelectorExpr); ok {
			callSelectors[sel] = true
			if !isPosTracked(call.Pos(), call.End()) && isStoreDerivedExpr(sel.X, derived) && !isStoreReadMethod(sel.Sel.Name) {
				found = append(found, foundCallSite{method: sel.Sel.Name, pos: call.Pos()})
			}
		}
		if !isPosTracked(call.Pos(), call.End()) && pkgIndex != nil {
			var candidates []*ast.FuncDecl
			switch fun := callFun.(type) {
			case *ast.Ident:
				if fn := pkgIndex.funcs[fun.Name]; fn != nil {
					candidates = []*ast.FuncDecl{fn}
				}
			case *ast.SelectorExpr:
				if !isStoreDerivedExpr(fun.X, derived) {
					candidates = pkgIndex.methods[fun.Sel.Name]
				}
			}
			for _, callee := range candidates {
				if callee == nil || callee.Type == nil || callee.Type.Params == nil {
					continue
				}
				paramNames := make([]string, 0)
				variadicLast := false
				params := callee.Type.Params.List
				for pIdx, field := range params {
					if pIdx == len(params)-1 {
						_, variadicLast = field.Type.(*ast.Ellipsis)
					}
					if len(field.Names) == 0 {
						paramNames = append(paramNames, "")
						continue
					}
					for _, n := range field.Names {
						paramNames = append(paramNames, n.Name)
					}
				}
				calleeDerived := map[string]bool{}
				var derivedIdx []string
				variadicRecorded := false
				for idx, arg := range call.Args {
					if idx < len(paramNames) {
						if paramNames[idx] != "" && isStoreDerivedExpr(arg, derived) {
							calleeDerived[paramNames[idx]] = true
							derivedIdx = append(derivedIdx, fmt.Sprintf("%d", idx))
						}
					} else if variadicLast && len(paramNames) > 0 && paramNames[len(paramNames)-1] != "" && isStoreDerivedExpr(arg, derived) {
						calleeDerived[paramNames[len(paramNames)-1]] = true
						if !variadicRecorded {
							derivedIdx = append(derivedIdx, "var")
							variadicRecorded = true
						}
					}
				}
				if len(calleeDerived) == 0 {
					continue
				}
				visitKey := funcDeclKey(callee) + "#" + strings.Join(derivedIdx, ",")
				if active[visitKey] {
					continue
				}
				active[visitKey] = true
				subSites := uncountedWritesWithDerived(callee.Body, calleeDerived, pkgIndex, active)
				delete(active, visitKey)
				for _, subSite := range subSites {
					found = append(found, foundCallSite{
						method: funcDeclKey(callee) + "/" + subSite.method,
						pos:    call.Pos(),
					})
				}
			}
		}
		return true
	})
	return found
}

func uncountedTestStoreWrites(fn *ast.FuncDecl, pkgIndex *pkgDeclIndex) []foundCallSite {
	active := map[string]bool{funcDeclKey(fn) + "#": true}
	return uncountedWritesWithDerived(fn.Body, nil, pkgIndex, active)
}

// isTestStoreSelector matches any ".testStore" selector, whatever the receiver
// expression is (tr.testStore, s.runner.testStore, ...), so a write cannot hide
// behind an indirection.
func isTestStoreSelector(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "testStore"
}

var storeExactReadMethods = map[string]bool{
	"BackendInfo":                   true,
	"StartAdmissionRevision":        true,
	"NativeIntervalEvidenceTrimmed": true,
}

func isStoreReadMethod(name string) bool {
	if storeExactReadMethods[name] {
		return true
	}
	for _, prefix := range storeReadMethodPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func TestUncountedTestStoreWritesDetectsAliasesAndForwarding(t *testing.T) {
	const src = `package api

type methodHelper struct{}

func (h *methodHelper) persistViaMethod(store testWriter) {
	store.SaveFromMethod(nil)
}

type genericHelper[A, B any] struct{}

func (h *genericHelper[A, B]) saveMultiGeneric(store testWriter) {
	store.SaveFromGeneric(nil)
}

func aliasAndHelperBypass(tr *TestRunner, h *methodHelper, gh *genericHelper[string, int], other testWriter) {
	plain := tr.testStore
	plain.UpdateTest("a", nil)

	var declAlias = tr.testStore
	declAlias.DeleteTest("b")

	if asserted, ok := tr.testStore.(testWriter); ok {
		asserted.SaveTest(nil)
	}
	(tr.testStore.SaveParen)(nil)

	helperWrite(tr.testStore)
	helperRead(tr.testStore)
	h.persistViaMethod(tr.testStore)
	gh.saveMultiGeneric(tr.testStore)
	genericFunc[string](tr.testStore)
	genericMultiFunc[string, int](tr.testStore)
	variadicHelper(other, tr.testStore)
	sliceHelper([]testWriter{tr.testStore})
	sliceHelper(append([]testWriter(nil), tr.testStore))
	fnVal := tr.testStore.SaveMethodValue
	_ = fnVal
	tr.trackDurableWrite(func() error {
		go func() {
			tr.testStore.SaveAsyncInTrack(nil)
		}()
		return nil
	})

	// Calling the same helper twice with store in arg 1 then arg 0 must catch arg 0 too.
	twoArgHelper(other, tr.testStore)
	twoArgHelper(tr.testStore, other)
}

func genericFunc[T any](store testWriter) {
	store.SaveFromGenericFunc(nil)
}

func genericMultiFunc[K, V any](store testWriter) {
	store.SaveFromGenericMultiFunc(nil)
}

func sliceHelper(stores []testWriter) {
	stores[0].SaveFromSlice(nil)
}

func variadicHelper(stores ...testWriter) {
	for _, s := range stores {
		s.SaveFromVariadic(nil)
	}
}

func helperWrite(store testWriter) {
	store.SaveTestFromHelper(nil)
}

func helperRead(store testWriter) {
	_ = store.GetTest("x")
}

func twoArgHelper(a, b testWriter) {
	a.SaveFirstArg(nil)
	b.GetSecondArg("x")
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "synthetic.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse synthetic: %v", err)
	}
	idx := buildPkgDeclIndex([]*ast.File{file})
	sites := uncountedTestStoreWrites(idx.funcs["aliasAndHelperBypass"], idx)
	got := make([]string, 0, len(sites))
	for _, s := range sites {
		got = append(got, s.method)
	}
	sort.Strings(got)
	want := []string{
		"DeleteTest",
		"SaveAsyncInTrack",
		"SaveMethodValue",
		"SaveParen",
		"SaveTest",
		"UpdateTest",
		"genericFunc/SaveFromGenericFunc",
		"genericHelper.saveMultiGeneric/SaveFromGeneric",
		"genericMultiFunc/SaveFromGenericMultiFunc",
		"helperWrite/SaveTestFromHelper",
		"methodHelper.persistViaMethod/SaveFromMethod",
		"sliceHelper/SaveFromSlice",
		"sliceHelper/SaveFromSlice",
		"twoArgHelper/SaveFirstArg",
		"variadicHelper/SaveFromVariadic",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("uncountedTestStoreWrites = %v, want %v", got, want)
	}
}
