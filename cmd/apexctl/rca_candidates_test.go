package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const rcaCandidatesAnswer = `{"schema":"apexload.rca_trial_candidates.v1","project_id":"shop","candidates":[
	{"analysis_id":"rca-1","run_id":"run-1","verdict":"confirmed","signature":"device_memory_growth","place":"Pixel 8 · Android 15","reviewers":["Ann"],"status":"candidate","needs":[{"code":"second_reviewer","text":"A second person."}]}],
	"truncated":true,"notes":["These are not evaluation trials."]}`

func TestRCATrialCandidates(t *testing.T) {
	asked, answer := 0, rcaCandidatesAnswer
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.Method != http.MethodGet || r.URL.EscapedPath() != "/api/v1/projects/shop%2Feu/root-cause/trial-candidates" {
			http.Error(w, r.Method+" "+r.URL.EscapedPath(), http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	run := func(target string) (string, error) {
		var out bytes.Buffer
		err := executeRCATrialCommand(context.Background(), []string{"candidates", "--project", "shop/eu", "--out", target, "--api", server.URL}, &out)
		return out.String(), err
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	root := t.TempDir()
	target := filepath.Join(root, "verdicts.json")
	said, err := run(target)
	if err != nil {
		t.Fatal(err)
	}
	var summary struct {
		Candidates int      `json:"candidates"`
		Truncated  bool     `json:"truncated"`
		Notes      []string `json:"notes"`
	}
	if err := json.Unmarshal([]byte(said), &summary); err != nil || summary.Candidates != 1 || !summary.Truncated || len(summary.Notes) != 1 {
		t.Fatalf("summary %s (%v)", said, err)
	}
	saved, err := os.ReadFile(target)
	if err != nil || !json.Valid(saved) || !strings.Contains(string(saved), "Pixel 8 · Android 15") {
		t.Fatalf("saved %s (%v)", saved, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v (%v)", info.Mode(), err)
	}

	// Neither a corpus nor a repository takes it, by whatever path; a file that is
	// there stays; and the controller is asked nothing.
	asked = 0
	corpus := filepath.Join(root, "corpus")
	write(filepath.Join(corpus, "manifest.json"), `{"schema":"apexload.rca_eval_manifest.v2","trials":[]}`)
	broken := filepath.Join(root, "broken")
	write(filepath.Join(broken, "manifest.json"), `{"schema":"apexload.rca_eval_manifest.v2","trials":[`)
	write(filepath.Join(corpus, "assessments", "a.json"), `{}`)
	own := filepath.Join(root, "docs", "qa", "rca-eval", "assessments")
	write(filepath.Join(own, "a.json"), `{}`)
	repo := filepath.Join(root, "repo")
	write(filepath.Join(repo, ".git"), "gitdir: elsewhere")
	write(filepath.Join(repo, "sub", "a"), "")
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(corpus, "assessments"), link); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		filepath.Join(corpus, "verdicts.json"):         "evaluation corpus",
		filepath.Join(corpus, "assessments", "v.json"): "evaluation corpus",
		filepath.Join(broken, "v.json"):                "evaluation corpus",
		filepath.Join(own, "v.json"):                   "evaluation corpus",
		filepath.Join(link, "v.json"):                  "evaluation corpus",
		root + "/repo/../corpus/v.json":                "evaluation corpus",
		filepath.Join(repo, "sub", "v.json"):           "repository",
		target:                                         "already exists",
		filepath.Join(corpus, "manifest.json"):         "already exists",
		filepath.Join(root, "nowhere", "v.json"):       "no such file",
	} {
		if _, err := run(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", path, err, want)
		}
	}
	if asked != 0 {
		t.Errorf("asked the controller %d times for refused files", asked)
	}
	if manifest, _ := os.ReadFile(filepath.Join(corpus, "manifest.json")); string(manifest) != `{"schema":"apexload.rca_eval_manifest.v2","trials":[]}` {
		t.Errorf("the manifest is now %s", manifest)
	}

	// Another manifest is no corpus, and an answer that is no export is not kept.
	other := filepath.Join(root, "other")
	write(filepath.Join(other, "manifest.json"), `{"name":"app"}`)
	if _, err := run(filepath.Join(other, "v.json")); err != nil {
		t.Error(err)
	}
	answer = `{"candidates":[]}`
	bad := filepath.Join(root, "bad.json")
	if _, err := run(bad); err == nil {
		t.Error("an answer without its schema was saved")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Errorf("left %s behind: %v", bad, err)
	}
	if err := executeRCATrialCommand(context.Background(), []string{"candidates", "--project", "shop"}, &bytes.Buffer{}); err == nil {
		t.Error("no --out was needed")
	}
}
