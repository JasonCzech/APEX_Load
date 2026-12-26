package storage

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestRCAVerdicts(t *testing.T) {
	s, now := rcaFixture(t)
	exerciseRCAVerdicts(t, s, now)
}

func TestRCAAcceptedCauses(t *testing.T) {
	s, now := rcaFixture(t)
	exerciseRCAAcceptedCauses(t, s, now)
}

func countRCAVerdicts(t *testing.T, s *SQLiteStore, test string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rca_verdicts WHERE test_id = ?`, test).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func exerciseRCAVerdicts(t *testing.T, s *SQLiteStore, now time.Time) {
	t.Helper()
	a, _, err := s.CreateRCAAnalysis("rca-p", "rca-run", digestA, []byte(`{}`), now)
	if err != nil {
		t.Fatal(err)
	}
	at, n := now, 0
	verdict := func(author, hypothesis, kind string) RCAVerdict {
		at, n = at.Add(time.Second), n+1
		v := RCAVerdict{ID: fmt.Sprintf("v-%d", n), ProjectID: "rca-p", TestID: "rca-run", AnalysisID: a.ID, Hypothesis: hypothesis, Verdict: kind, CreatedBy: author, AuthorKind: "user", AuthorName: "Name of " + author, CreatedAt: at}
		if kind == RCAVerdictActualCause {
			v.ActualCause = "a batch job"
		}
		return v
	}
	give := func(v RCAVerdict) string {
		t.Helper()
		if _, err := s.CreateRCAVerdict(v); err != nil {
			t.Fatal(err)
		}
		return v.ID
	}
	standing := func() (ids []string) {
		t.Helper()
		all, err := s.ListRCAVerdicts("rca-p", "rca-run", a.ID)
		if err != nil || len(all) != n {
			t.Fatalf("%d verdicts of %d, %v", len(all), n, err)
		}
		for _, v := range all {
			if v.SupersededAt == nil {
				ids = append(ids, v.ID)
			}
		}
		return ids
	}
	want := func(ids ...string) {
		t.Helper()
		if got := standing(); !slices.Equal(got, ids) {
			t.Fatalf("standing %v, want %v", got, ids)
		}
	}

	give(verdict("ann", "h1", RCAVerdictConfirmed))
	start, end := now.Add(-time.Minute), now
	whole := verdict("ann", "h1", RCAVerdictRejected)
	whole.CauseKey, whole.CauseLocus, whole.Signature, whole.Place, whole.EvidenceDigest, whole.Engine = "k", "device:Pixel 8", "device_memory", "Pixel 8", "d", "e"
	whole.Note, whole.FaultStart, whole.FaultEnd = "not this one", &start, &end
	annRejected := give(whole)
	want(annRejected) // The same author's on the same hypothesis takes its place.
	all, err := s.ListRCAVerdicts("rca-p", "rca-run", a.ID)
	if err != nil || all[0].SupersededAt == nil || !all[0].SupersededAt.Equal(whole.CreatedAt) {
		t.Fatalf("%+v %v", all, err)
	}
	got := all[1]
	if !got.FaultStart.Equal(start) || !got.FaultEnd.Equal(end) || !got.CreatedAt.Equal(whole.CreatedAt) {
		t.Fatalf("%+v", got)
	}
	got.FaultStart, got.FaultEnd, got.CreatedAt = whole.FaultStart, whole.FaultEnd, whole.CreatedAt
	if got != whole {
		t.Fatalf("%+v\n%+v", got, whole)
	}

	bobConfirmed := give(verdict("bob", "h1", RCAVerdictConfirmed))
	want(annRejected, bobConfirmed)
	bobNone := give(verdict("bob", "", RCAVerdictRejected))
	want(annRejected, bobNone) // None was right contradicts what bob confirmed, and nothing of ann's.
	bobActual := give(verdict("bob", "", RCAVerdictActualCause))
	want(annRejected, bobActual)
	bobSecond := give(verdict("bob", "h2", RCAVerdictConfirmed))
	want(annRejected, bobSecond)

	// What does not hold together is not stored.
	for name, change := range map[string]func(*RCAVerdict){
		"unknown verdict":                func(v *RCAVerdict) { v.Verdict = "maybe" },
		"confirmed nothing":              func(v *RCAVerdict) { v.Hypothesis = "" },
		"confirmed and another cause":    func(v *RCAVerdict) { v.ActualCause = "x" },
		"rejected and another signature": func(v *RCAVerdict) { v.Verdict, v.ActualSignature = RCAVerdictRejected, "retries" },
		"actual cause without one":       func(v *RCAVerdict) { v.Verdict = RCAVerdictActualCause },
		"no author":                      func(v *RCAVerdict) { v.CreatedBy = " " },
		"an end without a start":         func(v *RCAVerdict) { v.FaultEnd = &end },
		"an end before its start":        func(v *RCAVerdict) { v.FaultStart, v.FaultEnd = &end, &start },
		"another project's analysis":     func(v *RCAVerdict) { v.ProjectID = "rca-other" },
		"another run's analysis":         func(v *RCAVerdict) { v.TestID = "rca-else" },
	} {
		v := verdict("eve", "h1", RCAVerdictConfirmed)
		n--
		change(&v)
		if _, err := s.CreateRCAVerdict(v); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
	want(annRejected, bobSecond)

	current, err := s.CurrentRCAVerdicts("rca-p", 10)
	if err != nil || len(current) != 2 || current[0].ID != bobSecond || current[1].ID != annRejected || current[0].Revision != 1 || current[0].HasArchive || !current[1].FaultStart.Equal(start) {
		t.Fatalf("%+v %v", current, err)
	}
	if one, err := s.CurrentRCAVerdicts("rca-p", 1); err != nil || len(one) != 1 {
		t.Fatalf("%+v %v", one, err)
	}
	if none, err := s.CurrentRCAVerdicts("rca-other", 10); err != nil || len(none) != 0 {
		t.Fatalf("%+v %v", none, err)
	}

	// An imported analysis brings its verdicts, and leaves out what is not whole.
	if err := s.SaveTest(&TestRecord{ID: "rca-imported", ProjectID: "rca-p", Name: "run", Status: "COMPLETE", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportCompletedRCAAnalysis(&RCAAnalysis{ProjectID: "rca-p", TestID: "rca-imported", State: RCAStateCompleted, InputDigest: digestA, CreatedAt: now, Payload: []byte(`{}`), Verdicts: append(all, RCAVerdict{Verdict: "maybe", CreatedBy: "ann"})}, nil); err != nil {
		t.Fatal(err)
	}
	if got := countRCAVerdicts(t, s, "rca-imported"); got != 2 {
		t.Fatalf("%d imported verdicts", got)
	}
	if current, err = s.CurrentRCAVerdicts("rca-p", 10); err != nil || len(current) != 3 {
		t.Fatalf("%+v %v", current, err)
	}

	// Nobody uses up what an analysis keeps.
	for range MaxRCAVerdictsPerAuthor {
		give(verdict("carl", "h1", RCAVerdictRejected))
	}
	if _, err := s.CreateRCAVerdict(verdict("carl", "h1", RCAVerdictRejected)); !errors.Is(err, ErrRCAVerdictLimit) {
		t.Fatal(err)
	}
	n--
	for n < MaxRCAVerdictsPerAnalysis {
		give(verdict(fmt.Sprint("author-", n), "h1", RCAVerdictRejected))
	}
	if _, err := s.CreateRCAVerdict(verdict("dora", "h1", RCAVerdictRejected)); !errors.Is(err, ErrRCAVerdictLimit) {
		t.Fatal(err)
	}

	// They go with the run, and with the project.
	if err := s.DeleteTest("rca-run"); err != nil {
		t.Fatal(err)
	}
	if got := countRCAVerdicts(t, s, "rca-run"); got != 0 {
		t.Fatalf("%d verdicts outlived their run", got)
	}
	if err := s.DeleteProject("rca-p"); err != nil {
		t.Fatal(err)
	}
	if got := countRCAVerdicts(t, s, "rca-imported"); got != 0 {
		t.Fatalf("%d verdicts outlived their project", got)
	}
}

func exerciseRCAAcceptedCauses(t *testing.T, s *SQLiteStore, now time.Time) {
	t.Helper()
	cause := func(key string, days int) RCAAcceptedCause {
		return RCAAcceptedCause{ProjectID: "rca-p", CauseKey: key, Signature: "retries", Place: "api", Reason: "known", CreatedAt: now, CreatedBy: "ann", AuthorName: "Ann", ExpiresAt: now.AddDate(0, 0, days)}
	}
	for _, c := range []RCAAcceptedCause{cause("b", 9), cause("a", 5), cause("b", 2)} {
		if _, err := s.AcceptRCACause(c); err != nil {
			t.Fatal(err)
		}
	}
	list := func(project string) (keys []string) {
		t.Helper()
		causes, err := s.ListRCAAcceptedCauses(project)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range causes {
			keys = append(keys, c.CauseKey)
		}
		return keys
	}
	if got := list("rca-p"); !slices.Equal(got, []string{"b", "a"}) {
		t.Fatal(got)
	}
	stored, _ := s.ListRCAAcceptedCauses("rca-p")
	if want := cause("b", 2); !stored[0].ExpiresAt.Equal(want.ExpiresAt) || !stored[0].CreatedAt.Equal(want.CreatedAt) || stored[0].Reason != "known" || stored[0].Signature != "retries" || stored[0].Place != "api" || stored[0].CreatedBy != "ann" || stored[0].AuthorName != "Ann" {
		t.Fatalf("%+v", stored[0])
	}
	if got := list("rca-other"); got != nil {
		t.Fatal(got)
	}
	for name, change := range map[string]func(*RCAAcceptedCause){
		"no expiry":        func(c *RCAAcceptedCause) { c.ExpiresAt = time.Time{} },
		"an expiry before": func(c *RCAAcceptedCause) { c.ExpiresAt = now },
		"no reason":        func(c *RCAAcceptedCause) { c.Reason = " " },
		"no cause":         func(c *RCAAcceptedCause) { c.CauseKey = "" },
		"no author":        func(c *RCAAcceptedCause) { c.CreatedBy = "" },
		"no such project":  func(c *RCAAcceptedCause) { c.ProjectID = "rca-nowhere" },
	} {
		c := cause("c", 5)
		change(&c)
		if _, err := s.AcceptRCACause(c); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
	for _, want := range []bool{true, false} {
		if removed, err := s.RemoveRCAAcceptedCause("rca-p", "b"); err != nil || removed != want {
			t.Fatal(removed, err)
		}
	}
	for i := 1; i < MaxRCAAcceptedCausesPerProject; i++ {
		if _, err := s.db.Exec(`INSERT INTO rca_accepted_causes(project_id, cause_key, reason, created_at, created_by, expires_at) VALUES(?,?,?,?,?,?)`, "rca-p", fmt.Sprintf("k%03d", i), "known", now, "ann", now.AddDate(0, 0, 30)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AcceptRCACause(cause("z", 5)); !errors.Is(err, ErrRCAAcceptedCauseLimit) {
		t.Fatal(err)
	}
	if _, err := s.AcceptRCACause(cause("a", 6)); err != nil { // One there is may still be changed.
		t.Fatal(err)
	}

	if found, err := s.FindRCACause("rca-p", "a"); err != nil || found != nil {
		t.Fatalf("%+v %v", found, err)
	}
	if err := s.ImportCompletedRCAAnalysis(&RCAAnalysis{ProjectID: "rca-p", TestID: "rca-run", State: RCAStateCompleted, InputDigest: digestA, CreatedAt: now, Payload: []byte(`{}`),
		Index: &RCAAnalysisIndex{Hypotheses: []RCAIndexedHypothesis{{CauseKey: "a", Hypothesis: "h", Signature: "retries", Title: "Retries", Place: "api"}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if found, err := s.FindRCACause("rca-p", "a"); err != nil || found == nil || found.Title != "Retries" {
		t.Fatalf("%+v %v", found, err)
	}
	for _, c := range [][2]string{{"rca-other", "a"}, {"rca-p", "b"}, {"rca-p", ""}} {
		if found, err := s.FindRCACause(c[0], c[1]); err != nil || found != nil {
			t.Fatalf("%+v %v", found, err)
		}
	}
	if err := s.DeleteProject("rca-p"); err != nil {
		t.Fatal(err)
	}
	if got := list("rca-p"); got != nil {
		t.Fatalf("%v outlived their project", got)
	}
}
