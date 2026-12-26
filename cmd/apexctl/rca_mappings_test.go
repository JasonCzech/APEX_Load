package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// rcaMappingsController keeps decisions as the controller does and records
// the writes it receives.
type rcaMappingsController struct {
	decisions []rcaMappingDecision
	writes    []string
	conflict  bool
}

func (c *rcaMappingsController) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("project_id") != "shop" {
		http.Error(w, "project", http.StatusBadRequest)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/rca-mapping-candidates"):
		_, _ = w.Write([]byte(`{"analyses_read":3,"candidates":[{"id":"mapping-1","other_ids":["mapping-old"],"dependency":"http:api.shop.local","target":"entity:dynatrace:S1","label":"api","provider":"dynatrace","entity_id":"S1","gain":2,"run_count":3,"runs":[]},
			{"id":"mapping-2","dependency":"http:pay.shop.local","target":"workload:shop/pay","label":"shop/pay","node_id":"workload:shop/pay","gain":0,"run_count":1,"runs":[]}]}`))
	case r.Method == http.MethodGet:
		page := c.decisions
		if r.URL.Query().Get("offset") != "0" {
			page = page[min(len(page), 100):]
		}
		_ = json.NewEncoder(w).Encode(page[:min(len(page), 100)])
	default:
		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)
		c.writes = append(c.writes, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v1/analysis/rca-mappings")+" "+r.URL.Query().Get("revision")+" "+body.String())
		if c.conflict {
			http.Error(w, `{"error":"analytical definition revision conflict or resource limit"}`, http.StatusConflict)
			return
		}
		_, _ = w.Write([]byte(`{"id":"saved"}`))
	}
}

func TestRCAMappingsCommands(t *testing.T) {
	s1 := rcaMapping{Dependency: "http:api.shop.local", Provider: "dynatrace", EntityID: "S1"}
	decided := func(id, decision string, revision int64) rcaMappingDecision {
		m := s1
		m.Decision = decision
		return rcaMappingDecision{ID: id, Name: "api", Revision: revision, Definition: m}
	}
	deleted := decided("m0", "approved", 2)
	deleted.Deleted = true
	named := decided("m1", "approved", 2)
	named.Name, named.Definition.EntityName = "http:api.shop.local is api", "api"
	pair := []string{"--dependency", s1.Dependency, "--provider", s1.Provider, "--entity-id", s1.EntityID}
	for name, tc := range map[string]struct {
		args      []string
		decisions []rcaMappingDecision
		conflict  bool
		write     string
		err       string
		output    string
	}{
		"candidates":                 {args: []string{"candidates"}, output: `"gain": 2`},
		"list needs no id":           {args: []string{"list"}, decisions: []rcaMappingDecision{decided("m1", "approved", 1)}, output: `"m1"`},
		"approve a candidate":        {args: []string{"approve", "--candidate", "mapping-1"}, write: `POST   {"definition":{"dependency":"http:api.shop.local","provider":"dynatrace","entity_id":"S1","entity_name":"api","decision":"approved"},"name":"http:api.shop.local is api"}`},
		"approve by an older ID":     {args: []string{"approve", "--candidate", "mapping-old"}, write: `POST   {"definition":{"dependency":"http:api.shop.local","provider":"dynatrace","entity_id":"S1","entity_name":"api","decision":"approved"},"name":"http:api.shop.local is api"}`},
		"reject a node":              {args: []string{"reject", "--candidate", "mapping-2"}, write: `POST   {"definition":{"dependency":"http:pay.shop.local","node_id":"workload:shop/pay","decision":"rejected"},"name":"http:pay.shop.local is workload:shop/pay"}`},
		"a decided candidate":        {args: []string{"approve", "--candidate", "mapping-9"}, err: "decided since"},
		"revise the decision":        {args: append([]string{"approve"}, pair...), decisions: []rcaMappingDecision{decided("m1", "rejected", 4)}, write: `PUT /m1  {"definition":{"dependency":"http:api.shop.local","provider":"dynatrace","entity_id":"S1","decision":"approved"},"name":"api","revision":4}`},
		"by an older label":          {args: []string{"approve", "--dependency", "http:API.shop.local:443", "--provider", "dynatrace", "--entity-id", "S1"}, decisions: []rcaMappingDecision{decided("m1", "rejected", 4)}, write: `PUT /m1  {"definition":{"dependency":"http:api.shop.local"`},
		"the one in force":           {args: append([]string{"reject"}, pair...), decisions: []rcaMappingDecision{decided("m1", "rejected", 1), decided("m2", "approved", 3)}, write: `PUT /m2  {"definition":{"dependency":"http:api.shop.local","provider":"dynatrace","entity_id":"S1","decision":"rejected"},"name":"api","revision":3}`},
		"already so":                 {args: append([]string{"approve"}, pair...), decisions: []rcaMappingDecision{decided("m1", "approved", 2)}, output: `"m1"`},
		"another entity name":        {args: append([]string{"approve", "--entity-name", "Checkout API"}, pair...), decisions: []rcaMappingDecision{decided("m1", "approved", 2)}, write: `PUT /m1  {"definition":{"dependency":"http:api.shop.local","provider":"dynatrace","entity_id":"S1","entity_name":"Checkout API","decision":"approved"},"name":"api","revision":2}`},
		"the same entity name":       {args: append([]string{"approve", "--entity-name", "api"}, pair...), decisions: []rcaMappingDecision{named}, output: `"m1"`},
		"a name made of the old one": {args: append([]string{"approve", "--entity-name", "Checkout API"}, pair...), decisions: []rcaMappingDecision{named}, write: `PUT /m1  {"definition":{"dependency":"http:api.shop.local","provider":"dynatrace","entity_id":"S1","entity_name":"Checkout API","decision":"approved"},"name":"http:api.shop.local is Checkout API","revision":2}`},
		"one deleted since":          {args: append([]string{"approve"}, pair...), decisions: []rcaMappingDecision{deleted}, write: `POST   {"definition":{"dependency":"http:api.shop.local","provider":"dynatrace","entity_id":"S1","decision":"approved"},"name":"http:api.shop.local is S1"}`},
		"beside a deleted one":       {args: append([]string{"approve"}, pair...), decisions: []rcaMappingDecision{deleted, decided("m1", "rejected", 1)}, write: "PUT /m1"},
		"list without deleted":       {args: []string{"list"}, decisions: []rcaMappingDecision{deleted}, output: "[]"},
		"changed since read":         {args: append([]string{"approve", "--revision", "1"}, pair...), decisions: []rcaMappingDecision{decided("m1", "rejected", 2)}, err: "at revision 2, not 1"},
		"changed as it saved":        {args: append([]string{"approve"}, pair...), decisions: []rcaMappingDecision{decided("m1", "rejected", 2)}, conflict: true, err: "revision conflict", write: "PUT /m1"},
		"deleted since read":         {args: append([]string{"approve", "--revision", "1"}, pair...), err: "no decision to revise"},
		"delete":                     {args: []string{"delete", "--id", "m1", "--revision", "2"}, write: "DELETE /m1 2"},
		"delete at no version":       {args: []string{"delete", "--id", "m1"}, err: "--revision"},
		"half a pair":                {args: []string{"approve", "--dependency", "x", "--provider", "dynatrace"}, err: "a pair is"},
		"both kinds of target":       {args: append([]string{"approve", "--node-id", "service:x"}, pair...), err: "a pair is"},
		"no pair":                    {args: []string{"approve"}, err: "--candidate"},
		"an id to approve":           {args: []string{"approve", "--id", "m1"}, err: "not --id"},
		"unknown":                    {args: []string{"merge"}, err: "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			controller := &rcaMappingsController{decisions: tc.decisions, conflict: tc.conflict}
			s := httptest.NewServer(controller)
			defer s.Close()
			var output bytes.Buffer
			err := executeWorkflowCommand(context.Background(), "rca", append(append([]string{"mappings"}, tc.args...), "--project", "shop", "--api", s.URL), &output)
			if (err != nil) != (tc.err != "") || err != nil && !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("error %v, want %q", err, tc.err)
			}
			if !strings.Contains(output.String(), tc.output) {
				t.Fatalf("output %s", output.String())
			}
			if tc.write == "" && len(controller.writes) != 0 || tc.write != "" && (len(controller.writes) != 1 || !strings.HasPrefix(controller.writes[0], tc.write)) {
				t.Fatalf("writes %q, want %q", controller.writes, tc.write)
			}
		})
	}
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"mappings", "list"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "--project") {
		t.Fatalf("no project: %v", err)
	}
	var help bytes.Buffer
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"mappings"}, &help); err != nil || !strings.Contains(help.String(), "rca mappings candidates") {
		t.Fatalf("help: %v %s", err, help.String())
	}
}

// The pair's decision may be on any page.
func TestRCAMappingsReadsEveryPage(t *testing.T) {
	controller := &rcaMappingsController{}
	for range 100 {
		controller.decisions = append(controller.decisions, rcaMappingDecision{ID: "other", Revision: 1, Definition: rcaMapping{Dependency: "y", NodeID: "service:y", Decision: "approved"}})
	}
	controller.decisions = append(controller.decisions, rcaMappingDecision{ID: "last", Name: "x", Revision: 1, Definition: rcaMapping{Dependency: "x", NodeID: "service:x", Decision: "rejected"}})
	s := httptest.NewServer(controller)
	defer s.Close()
	if err := executeWorkflowCommand(context.Background(), "rca", []string{"mappings", "approve", "--project", "shop", "--dependency", "x", "--node-id", "service:x", "--api", s.URL}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(controller.writes) != 1 || !strings.HasPrefix(controller.writes[0], "PUT /last") {
		t.Fatalf("%q", controller.writes)
	}
}
