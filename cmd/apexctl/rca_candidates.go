package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	rcaTrialCandidatesSchema = "apexload.rca_trial_candidates.v1"
	rcaCorpusDirectory       = "docs/qa/rca-eval"
)

// executeRCATrialCandidates writes what a project's analysts say its runs' causes
// were to a local file, for somebody to curate evaluation trials from. The file
// is no part of a corpus and is refused inside one, or inside a repository: it
// names customers' systems and people.
func executeRCATrialCandidates(ctx context.Context, args []string, out io.Writer) error {
	flags := newAnalysisCLIFlags("rca trial candidates")
	project := flags.set.String("project", "", "project ID")
	target := flags.set.String("out", "", "file to create")
	if done, err := flags.parse(args, rcaTrialUsage, out); done || err != nil {
		return err
	}
	if strings.TrimSpace(*project) == "" || *target == "" {
		return errors.New("rca trial candidates needs --project and --out")
	}
	path, err := rcaCandidatesPath(*target)
	if err != nil {
		return err
	}
	client, err := flags.client()
	if err != nil {
		return err
	}
	data, err := client.workflowRequest(ctx, http.MethodGet, "/api/v1/projects/"+url.PathEscape(*project)+"/root-cause/trial-candidates", nil, "")
	if err != nil {
		return err
	}
	var list struct {
		Schema     string            `json:"schema"`
		Candidates []json.RawMessage `json:"candidates"`
		Truncated  bool              `json:"truncated"`
		Notes      []string          `json:"notes"`
	}
	if err := json.Unmarshal(data, &list); err != nil || list.Schema != rcaTrialCandidatesSchema {
		return fmt.Errorf("the controller's answer is not a %s", rcaTrialCandidatesSchema)
	}
	var pretty bytes.Buffer
	if err := writeIndentedJSON(&pretty, data, "trial candidates"); err != nil {
		return err
	}
	if err := writeNewPrivateFile(path, pretty.Bytes()); err != nil {
		return err
	}
	summary, err := json.Marshal(struct {
		Out        string   `json:"out"`
		Candidates int      `json:"candidates"`
		Truncated  bool     `json:"truncated,omitempty"`
		Notes      []string `json:"notes"`
	}{path, len(list.Candidates), list.Truncated, list.Notes})
	if err != nil {
		return err
	}
	return writeIndentedJSON(out, summary, "summary")
}

// rcaCandidatesPath is where the file goes, its links followed. It fails for a
// place in or below a corpus or a Git repository.
func rcaCandidatesPath(target string) (string, error) {
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", fmt.Errorf("--out: %w", err)
	}
	path := filepath.Join(dir, filepath.Base(abs))
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("%s already exists: name a new file", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("--out: %w", err)
	}
	return path, checkOutsideRCACorpus(path)
}

// checkOutsideRCACorpus fails for a file, its links followed, in or below a corpus
// or a Git repository.
func checkOutsideRCACorpus(path string) error {
	for at := filepath.Dir(path); ; at = filepath.Dir(at) {
		corpus, err := isRCACorpus(at)
		if err != nil {
			return err
		}
		if corpus {
			return fmt.Errorf("%s is in the evaluation corpus %s: it is no trial and can name customers' systems and people, so keep it elsewhere", path, at)
		}
		if _, err := os.Lstat(filepath.Join(at, ".git")); err == nil {
			return fmt.Errorf("%s is in the repository %s: it can name customers' systems and people, so keep it elsewhere", path, at)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("cannot tell whether %s is in a repository: %w", path, err)
		}
		if at == filepath.Dir(at) {
			return nil
		}
	}
}

// readOutsideRCACorpus reads a file that names customers' systems and people, and
// refuses one from where it could be committed.
func readOutsideRCACorpus(name string, limit int64) ([]byte, error) {
	path, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return nil, err
	}
	if err := checkOutsideRCACorpus(path); err != nil {
		return nil, err
	}
	return readBounded(path, limit)
}

// isRCACorpus reports whether a directory is an evaluation corpus: this
// project's own, or any with a manifest of one, readable or not.
func isRCACorpus(dir string) (bool, error) {
	if strings.HasSuffix(filepath.ToSlash(dir), "/"+rcaCorpusDirectory) {
		return true, nil
	}
	file, err := os.Open(filepath.Join(dir, "manifest.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cannot tell whether %s is an evaluation corpus: %w", dir, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxRCAFaultJournalSize))
	if err != nil {
		return false, fmt.Errorf("cannot tell whether %s is an evaluation corpus: %w", dir, err)
	}
	return bytes.Contains(data, []byte("apexload.rca_eval_manifest.")), nil
}

// writeNewPrivateFile creates a file only its owner can read. It replaces none,
// and leaves none behind when it fails.
func writeNewPrivateFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}
