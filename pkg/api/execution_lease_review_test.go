package api

// Review of the HA-11/HA-13 fixes (HA/failover audit 2026-11-27): every
// not-leader refusal is the coded answer, the execution-readiness route names
// the lease holder only to authenticated callers, and the holder metric is
// valid Prometheus text whatever the controller identity holds.

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

// plainNotLeader503Sites lists the places in src where errNotExecutionLeader
// is answered with a plain 503 rather than writeNotExecutionLeader: a branch
// on errors.Is(..., errNotExecutionLeader), or the error of
// captureExecutionLeaseTerm, that writes 503 with writeError, assigns
// http.StatusServiceUnavailable or returns it as a status.
func plainNotLeader503Sites(t *testing.T, fset *token.FileSet, file *ast.File) []string {
	t.Helper()
	var sites []string
	report := func(body []ast.Stmt) {
		for _, stmt := range body {
			ast.Inspect(stmt, func(n ast.Node) bool {
				var hit bool
				switch n := n.(type) {
				case *ast.CallExpr:
					if ident, ok := n.Fun.(*ast.Ident); ok && ident.Name == "writeError" && len(n.Args) > 1 {
						hit = isServiceUnavailableExpr(n.Args[1])
					}
				case *ast.AssignStmt:
					for _, rhs := range n.Rhs {
						hit = hit || isServiceUnavailableExpr(rhs)
					}
				case *ast.ReturnStmt:
					for _, result := range n.Results {
						hit = hit || isServiceUnavailableExpr(result)
					}
				}
				if hit {
					sites = append(sites, fset.Position(n.Pos()).String())
				}
				return true
			})
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.IfStmt:
			if mentionsNotLeaderIs(n.Cond) {
				report(n.Body.List)
			}
			if name, ok := leaseTermErrorName(n.Init); ok && isNotNilCheck(n.Cond, name) {
				report(n.Body.List)
			}
		case *ast.CaseClause:
			for _, expr := range n.List {
				if mentionsNotLeaderIs(expr) {
					report(n.Body)
					break
				}
			}
		case *ast.BlockStmt:
			for i := 0; i+1 < len(n.List); i++ {
				name, ok := leaseTermErrorName(n.List[i])
				next, isIf := n.List[i+1].(*ast.IfStmt)
				if ok && isIf && next.Init == nil && isNotNilCheck(next.Cond, name) {
					report(next.Body.List)
				}
			}
		}
		return true
	})
	return sites
}

func isServiceUnavailableExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.SelectorExpr:
		pkg, ok := e.X.(*ast.Ident)
		return ok && pkg.Name == "http" && e.Sel.Name == "StatusServiceUnavailable"
	case *ast.BasicLit:
		return e.Kind == token.INT && e.Value == "503"
	}
	return false
}

func mentionsNotLeaderIs(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Is" {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "errors" {
			return true
		}
		if target, ok := call.Args[1].(*ast.Ident); ok && target.Name == "errNotExecutionLeader" {
			found = true
		}
		return true
	})
	return found
}

// leaseTermErrorName is the error variable of `term, err :=
// ....captureExecutionLeaseTerm()`.
func leaseTermErrorName(stmt ast.Stmt) (string, bool) {
	assign, ok := stmt.(*ast.AssignStmt)
	if !ok || len(assign.Lhs) != 2 || len(assign.Rhs) != 1 {
		return "", false
	}
	call, ok := assign.Rhs[0].(*ast.CallExpr)
	if !ok {
		return "", false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "captureExecutionLeaseTerm" {
		return "", false
	}
	ident, ok := assign.Lhs[1].(*ast.Ident)
	if !ok || ident.Name == "_" {
		return "", false
	}
	return ident.Name, true
}

func isNotNilCheck(expr ast.Expr, name string) bool {
	binary, ok := expr.(*ast.BinaryExpr)
	if !ok || binary.Op != token.NEQ {
		return false
	}
	ident, ok := binary.X.(*ast.Ident)
	null, isNil := binary.Y.(*ast.Ident)
	return ok && isNil && ident.Name == name && null.Name == "nil"
}

// The guard recognises each shape the review found.
func TestPlainNotLeader503GuardFlagsTheReviewedShapes(t *testing.T) {
	const src = `package api
func a(w http.ResponseWriter, err error) {
	status := http.StatusConflict
	if errors.Is(err, errNotExecutionLeader) {
		status = http.StatusServiceUnavailable
	}
	writeError(w, status, err.Error())
}
func b(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNotExecutionLeader), errors.Is(err, errRunPolicyStoreUnavailable):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	}
}
func c(err error) (int, error) {
	if errors.Is(err, errNotExecutionLeader) {
		return http.StatusServiceUnavailable, err
	}
	return 0, nil
}
func d(s *Server, w http.ResponseWriter) {
	term, leaseErr := s.runner.captureExecutionLeaseTerm()
	if leaseErr != nil {
		writeError(w, 503, leaseErr.Error())
		return
	}
	_ = term
}
func e(s *Server, w http.ResponseWriter, err error) {
	if errors.Is(err, errNotExecutionLeader) {
		writeNotExecutionLeader(w, "", err)
		return
	}
	writeError(w, http.StatusServiceUnavailable, "unrelated")
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "shapes.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if sites := plainNotLeader503Sites(t, fset, file); len(sites) != 4 {
		t.Fatalf("guard found %d sites %v, want the 4 plain not-leader 503s (a-d) and not e's unrelated 503", len(sites), sites)
	}
}

// Review finding 1: no request path answers errNotExecutionLeader (or a
// post-gate lease-term capture failure) with a plain 503; each goes through
// writeNotExecutionLeader (503, code not_execution_leader, Retry-After: 1).
func TestNoRequestPathAnswersNotLeaderWithAPlain503(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var sites []string
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		sites = append(sites, plainNotLeader503Sites(t, fset, file)...)
	}
	if len(sites) > 0 {
		t.Fatalf("errNotExecutionLeader answered with a plain 503 (use writeNotExecutionLeader):\n%s", strings.Join(sites, "\n"))
	}
}

// The CI start refusal and the dataset import's post-gate term capture give
// the coded answer.
func TestDeeperNotLeaderRefusalsAnswerTheCodedRefusal(t *testing.T) {
	_ = captureLogs(t)
	store := openLeaseTestStore(t)
	server := NewServer(ServerConfig{Store: store})
	// No leadership (the gate passes) but a durable fence: no term can be
	// captured, as after a step-down between the gate and the capture.
	server.runner.durableExecutionFence = true

	resp := httptest.NewRecorder()
	server.respondFailedCIRunStart(resp, httptest.NewRequest(http.MethodPost, "/api/v1/ci/runs", nil),
		&ManagedTest{ID: "ci-run-1"}, "start", errors.Join(errors.New("start"), errNotExecutionLeader))
	assertNotExecutionLeaderAnswer(t, resp)
	var body map[string]any
	_ = json.Unmarshal(resp.Body.Bytes(), &body)
	if body["test_id"] != "ci-run-1" {
		t.Fatalf("CI start refusal = %s, want test_id ci-run-1", resp.Body.String())
	}

	resp = httptest.NewRecorder()
	server.handleImportRunDataset(resp, httptest.NewRequest(http.MethodPost, "/api/v1/tests/import", strings.NewReader("")))
	assertNotExecutionLeaderAnswer(t, resp)
}

// Review finding 2: the public execution-readiness route keeps the lease's
// state and generation for every caller but names the holder (and its term's
// times) only to an authenticated one.
func TestExecutionReadinessNamesTheHolderOnlyToAuthenticatedCallers(t *testing.T) {
	store := openLeaseTestStore(t)
	follower, leader := newFollowerServer(t, store, "controller-a")
	_, generation := leader.executionLeaseTerm()
	enableTrustedHeaderAuth(t, follower)

	read := func(mutate func(*http.Request)) (int, string, ExecutionReadinessResponse) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/execution-readiness", nil)
		if mutate != nil {
			mutate(req)
		}
		resp := httptest.NewRecorder()
		follower.mux.ServeHTTP(resp, req)
		var body ExecutionReadinessResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s: %v", resp.Body.String(), err)
		}
		return resp.Code, resp.Body.String(), body
	}

	for name, mutate := range map[string]func(*http.Request){
		"anonymous":           nil,
		"invalid API key":     func(r *http.Request) { r.Header.Set("Authorization", "Bearer not-a-key") },
		"unknown session":     func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "apexload_session", Value: "nope"}) },
		"empty identity name": func(r *http.Request) { r.Header.Set("X-Auth-Request-User", "  ") },
	} {
		code, raw, body := read(mutate)
		lease := body.ExecutionLease
		if code != http.StatusServiceUnavailable || lease == nil || lease.State != executionLeaseStateHeld || lease.Generation != generation {
			t.Fatalf("%s: readiness = %d %s, want 503 with the held lease at generation %d", name, code, raw, generation)
		}
		if lease.Holder != "" || lease.HolderIsSelf != nil || lease.AcquiredAt != nil || lease.ExpiresAt != nil ||
			strings.Contains(raw, "controller-a") || strings.Contains(raw, `"holder`) {
			t.Fatalf("%s: an unauthenticated caller sees the holder: %s", name, raw)
		}
	}

	code, raw, body := read(func(r *http.Request) { r.Header.Set("X-Auth-Request-User", "viewer-1") })
	lease := body.ExecutionLease
	if code != http.StatusServiceUnavailable || lease == nil || lease.State != executionLeaseStateHeld || lease.Generation != generation {
		t.Fatalf("authenticated readiness = %d %s, want 503 with the held lease", code, raw)
	}
	if lease.Holder != "controller-a" || lease.HolderIsSelf == nil || *lease.HolderIsSelf || lease.AcquiredAt == nil || lease.ExpiresAt == nil {
		t.Fatalf("an authenticated caller sees %s, want holder controller-a, holder_is_self false and the term's times", raw)
	}
}

// Review finding 3: the holder metric's label values are escaped per the
// Prometheus text exposition format, so any controller identity scrapes.
func TestExecutionLeaseHolderMetricIsValidPrometheusText(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"controller-a", "controller-a"},
		{`say "hi"`, `say \"hi\"`},
		{`back\slash`, `back\\slash`},
		{"two\nlines", `two\nlines`},
		{"tab\there", "tab\there"},
		{"bad\xffbyte", "bad�byte"},
		{"pod-é/ünïcode", "pod-é/ünïcode"},
	} {
		if got := prometheusLabelValue(tc.in); got != tc.want {
			t.Errorf("prometheusLabelValue(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	for _, holder := range []string{`q"uote`, `back\slash`, "new\nline", "bad\xff\xfeutf8", "mixed \"\\\n\xc3("} {
		server := &Server{leadership: newExecutionLeadership(nil, "self"), haExecution: true}
		self := false
		server.executionLeaseView = executionLeaseObserver{
			last:   ExecutionLeaseObservation{State: executionLeaseStateHeld, Holder: holder, HolderIsSelf: &self, Generation: 7, ObservedAt: time.Now().UTC()},
			readAt: time.Now(),
			valid:  true,
		}
		var metrics strings.Builder
		server.writeExecutionLeaseMetrics(&metrics)
		parser := expfmt.NewTextParser(model.UTF8Validation)
		families, err := parser.TextToMetricFamilies(strings.NewReader(metrics.String()))
		if err != nil {
			t.Fatalf("holder %q: the scrape does not parse: %v\n%s", holder, err, metrics.String())
		}
		family := families["apexload_execution_lease_holder"]
		if family == nil || len(family.GetMetric()) != 1 {
			t.Fatalf("holder %q: no holder series in\n%s", holder, metrics.String())
		}
		labels := map[string]string{}
		for _, pair := range family.GetMetric()[0].GetLabel() {
			labels[pair.GetName()] = pair.GetValue()
		}
		if want := strings.ToValidUTF8(holder, "�"); labels["holder"] != want || labels["state"] != "held" || labels["self"] != "false" {
			t.Fatalf("holder %q: labels = %q, want holder %q, state held, self false", holder, labels, want)
		}
	}
}
