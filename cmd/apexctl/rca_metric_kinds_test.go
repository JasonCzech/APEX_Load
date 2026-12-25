package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRCAMetricKindsCommands(t *testing.T) {
	const first = `{"id":"a","name":"x of prom","revision":4,"definition":{"source_id":"prom","metric":"pool_busy","kind":"pool","bound":20,"unit":"connections"}}`
	const second = `{"id":"b","name":"x of prom","revision":1,"definition":{"source_id":"prom","metric":"pool_busy","kind":"cpu"}}`
	const deleted = `{"id":"0","name":"gone","revision":9,"deleted":true,"definition":{"source_id":"prom","metric":"pool_busy","kind":"cpu"}}`
	set := func(more ...string) []string {
		return append([]string{"set", "--source", "prom", "--metric", "pool_busy"}, more...)
	}
	for name, tc := range map[string]struct {
		args, stored       []string
		write, err, output string
		conflict           bool
	}{
		"list without deleted":   {args: []string{"list"}, stored: []string{deleted, first}, output: `"revision": 4`},
		"a first decision":       {args: set("--kind", "pool", "--bound", "0", "--unit", "connections", "--polarity", "higher_is_worse"), stored: []string{deleted}, write: `POST   {"definition":{"source_id":"prom","metric":"pool_busy","kind":"pool","polarity":"higher_is_worse","bound":0,"unit":"connections"},"name":"pool_busy of prom"}`},
		"the one that applies":   {args: set("--kind", "none"), stored: []string{second, first}, write: `PUT /a  {"definition":{"source_id":"prom","metric":"pool_busy","kind":"none"},"name":"x of prom","revision":4}`},
		"already so":             {args: set("--kind", "pool", "--bound", "20", "--unit", "connections"), stored: []string{first}, output: `"id": "a"`},
		"changed since read":     {args: set("--kind", "cpu", "--revision", "3"), stored: []string{first}, err: "at revision 4, not 3"},
		"changed as it saved":    {args: set("--kind", "cpu"), stored: []string{first}, conflict: true, write: "PUT /a", err: "revision conflict"},
		"deleted since read":     {args: set("--kind", "cpu", "--revision", "3"), err: "no decision to revise"},
		"delete":                 {args: []string{"delete", "--id", "a", "--revision", "4"}, write: "DELETE /a 4"},
		"delete at no version":   {args: []string{"delete", "--id", "a"}, err: "--revision"},
		"no kind":                {args: set(), err: "--kind"},
		"no such kind":           {args: set("--kind", "warp"), err: `unknown kind "warp"`},
		"a bound that is none":   {args: set("--kind", "cpu", "--bound", "x"), err: "bound"},
		"a decision to list":     {args: []string{"list", "--kind", "cpu"}, err: "does not take"},
		"an id to set":           {args: set("--kind", "cpu", "--id", "a"), err: "not --id"},
		"unknown":                {args: []string{"merge"}, err: "unknown"},
		"the kinds need no host": {args: []string{"kinds"}, output: "cache_hit"},
	} {
		t.Run(name, func(t *testing.T) {
			var writes []string
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("project_id") != "shop" || !strings.HasPrefix(r.URL.Path, rcaMetricKindsRoute) {
					t.Errorf("%s %s", r.Method, r.URL)
				}
				if r.Method == http.MethodGet {
					_, _ = io.WriteString(w, "["+strings.Join(tc.stored, ",")+"]")
					return
				}
				body, _ := io.ReadAll(r.Body)
				writes = append(writes, r.Method+" "+strings.TrimPrefix(r.URL.Path, rcaMetricKindsRoute)+" "+r.URL.Query().Get("revision")+" "+string(body))
				if tc.conflict {
					http.Error(w, `{"error":"analytical definition revision conflict or resource limit"}`, http.StatusConflict)
					return
				}
				_, _ = io.WriteString(w, `{"id":"saved"}`)
			}))
			defer s.Close()
			var output bytes.Buffer
			err := executeWorkflowCommand(context.Background(), "rca", append(append([]string{"metric-kinds"}, tc.args...), "--project", "shop", "--api", s.URL), &output)
			if (err != nil) != (tc.err != "") || err != nil && !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("error %v, want %q", err, tc.err)
			}
			if !strings.Contains(output.String(), tc.output) {
				t.Fatalf("output %s", output.String())
			}
			if tc.write == "" && len(writes) != 0 || tc.write != "" && (len(writes) != 1 || !strings.HasPrefix(writes[0], tc.write)) {
				t.Fatalf("writes %q, want %q", writes, tc.write)
			}
			if name == "list without deleted" {
				var rows []json.RawMessage
				if json.Unmarshal(output.Bytes(), &rows) != nil || len(rows) != 1 {
					t.Fatalf("lists %s", output.String())
				}
			}
		})
	}
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"metric-kinds", "list"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "--project") {
		t.Fatalf("no project: %v", err)
	}
	var help bytes.Buffer
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"metric-kinds"}, &help); err != nil || !strings.Contains(help.String(), "rca metric-kinds set") {
		t.Fatalf("help: %v %s", err, help.String())
	}
}
