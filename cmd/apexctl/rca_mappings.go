package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jasonczech/apexload/pkg/rca"
)

const rcaMappingsUsage = `Usage:
  apexctl rca mappings candidates --project ID
  apexctl rca mappings list --project ID
  apexctl rca mappings approve|reject --project ID --candidate ID
  apexctl rca mappings approve|reject --project ID --dependency LABEL
      (--node-id ID | --provider NAME --entity-id ID [--entity-name NAME]) [--revision N]
  apexctl rca mappings delete --project ID --id ID --revision N

candidates lists the mappings the project's recent root-cause analyses offered
and nobody has decided, those that would raise confidence most first. approve
and reject save the decision for one pair: they revise the pair's decision
when it has one, and --revision refuses if it changed since you read it.
Approving a pair again with another --entity-name corrects its name.
Analyze a run again to use a decision (apexctl rca analyze).

Common flags: --api URL --api-key KEY --bearer-token TOKEN`

const (
	rcaDecisionsPage       = 100
	rcaDecisionsPerProject = 1000
	rcaMappingsRoute       = "/api/v1/analysis/rca-mappings"
)

// rcaMapping is a mapping decision as the controller stores it.
type rcaMapping struct {
	Dependency string `json:"dependency"`
	Provider   string `json:"provider,omitempty"`
	EntityID   string `json:"entity_id,omitempty"`
	EntityName string `json:"entity_name,omitempty"`
	NodeID     string `json:"node_id,omitempty"`
	Decision   string `json:"decision"`
}

func (m rcaMapping) samePair(other rcaMapping) bool {
	return m.Dependency == other.Dependency && m.Provider == other.Provider && m.EntityID == other.EntityID && m.NodeID == other.NodeID
}

type rcaMappingDecision struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Revision   int64      `json:"revision"`
	Deleted    bool       `json:"deleted,omitempty"`
	Definition rcaMapping `json:"definition"`
}

func executeRCAMappingsCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, err := fmt.Fprintln(out, rcaMappingsUsage)
		return err
	}
	verb := args[0]
	flags := newAnalysisCLIFlags("rca mappings " + verb)
	project := flags.set.String("project", "", "project ID")
	id := flags.set.String("id", "", "decision ID")
	revision := flags.set.Int64("revision", 0, "revision the decision was read at")
	candidate := flags.set.String("candidate", "", "mapping candidate ID")
	var pair rcaMapping
	flags.set.StringVar(&pair.Dependency, "dependency", "", "dependency label, such as http:api.example.test")
	flags.set.StringVar(&pair.Provider, "provider", "", "monitoring provider of the entity")
	flags.set.StringVar(&pair.EntityID, "entity-id", "", "provider entity ID")
	flags.set.StringVar(&pair.EntityName, "entity-name", "", "provider entity name")
	flags.set.StringVar(&pair.NodeID, "node-id", "", "graph node, such as workload:<namespace>/<name>")
	if done, err := flags.parse(args[1:], rcaMappingsUsage, out); done || err != nil {
		return err
	}
	if strings.TrimSpace(*project) == "" {
		return fmt.Errorf("rca mappings %s needs --project", verb)
	}
	if *revision < 0 {
		return errors.New("--revision must be positive")
	}
	scope := url.Values{"project_id": {*project}}
	switch verb {
	case "list", "candidates", "delete":
		if *candidate != "" || pair != (rcaMapping{}) {
			return fmt.Errorf("rca mappings %s does not take a candidate or a pair", verb)
		}
		if verb == "delete" && (strings.TrimSpace(*id) == "" || *revision == 0) {
			return errors.New("rca mappings delete needs --id and --revision")
		}
	case "approve", "reject":
		switch {
		case *id != "":
			return fmt.Errorf("rca mappings %s takes --candidate or a pair, not --id", verb)
		case (*candidate != "") == (pair != rcaMapping{}):
			return fmt.Errorf("rca mappings %s needs --candidate, or --dependency and what it is", verb)
		case *candidate == "" && (pair.Dependency == "" || (pair.NodeID != "") == (pair.Provider != "" || pair.EntityID != "") || pair.NodeID == "" && (pair.Provider == "" || pair.EntityID == "")):
			return errors.New("a pair is --dependency with --node-id, or with --provider and --entity-id")
		}
	default:
		return fmt.Errorf("unknown rca mappings command %q (list, candidates, approve, reject or delete)", verb)
	}
	client, err := flags.client()
	if err != nil {
		return err
	}
	switch verb {
	case "candidates":
		data, err := client.workflowRequest(ctx, http.MethodGet, "/api/v1/analysis/rca-mapping-candidates?"+scope.Encode(), nil, "")
		if err != nil {
			return err
		}
		return writeIndentedJSON(out, data, "mapping candidates response")
	case "list":
		decisions, err := client.rcaDecisions(ctx, rcaMappingsRoute, scope)
		if err != nil {
			return err
		}
		data, err := json.Marshal(decisions)
		if err != nil {
			return err
		}
		return writeIndentedJSON(out, data, "mapping response")
	case "delete":
		scope.Set("revision", strconv.FormatInt(*revision, 10))
		data, err := client.workflowRequest(ctx, http.MethodDelete, rcaMappingsRoute+"/"+url.PathEscape(*id)+"?"+scope.Encode(), nil, "")
		if err != nil {
			return err
		}
		return writeIndentedJSON(out, data, "mapping response")
	}
	if *candidate != "" {
		if pair, err = client.rcaMappingCandidate(ctx, scope, *candidate); err != nil {
			return err
		}
	}
	pair.Decision = rca.MappingApproved
	if verb == "reject" {
		pair.Decision = rca.MappingRejected
	}
	return client.decideRCAMapping(ctx, scope, pair, *candidate == "" && pair.EntityName != "", *revision, out)
}

// rcaDecisions reads every page of a project's decisions at a route: those about
// mappings, or about what metrics measure. The controller lists a deleted one by
// its last revision; it decides nothing.
func (c *ApiClient) rcaDecisions(ctx context.Context, route string, scope url.Values) ([]json.RawMessage, error) {
	decisions := []json.RawMessage{}
	for offset := 0; offset < rcaDecisionsPerProject; offset += rcaDecisionsPage {
		query := url.Values{"project_id": scope["project_id"], "limit": {strconv.Itoa(rcaDecisionsPage)}, "offset": {strconv.Itoa(offset)}}
		data, err := c.workflowRequest(ctx, http.MethodGet, route+"?"+query.Encode(), nil, "")
		if err != nil {
			return nil, err
		}
		var page []json.RawMessage
		if err := json.Unmarshal(data, &page); err != nil {
			return nil, fmt.Errorf("decode decisions: %w", err)
		}
		for _, row := range page {
			var decision struct {
				Deleted bool `json:"deleted"`
			}
			if err := json.Unmarshal(row, &decision); err != nil {
				return nil, fmt.Errorf("decode decision: %w", err)
			}
			if !decision.Deleted {
				decisions = append(decisions, row)
			}
		}
		if len(page) < rcaDecisionsPage {
			break
		}
	}
	return decisions, nil
}

func (c *ApiClient) rcaMappingCandidate(ctx context.Context, scope url.Values, id string) (rcaMapping, error) {
	data, err := c.workflowRequest(ctx, http.MethodGet, "/api/v1/analysis/rca-mapping-candidates?"+scope.Encode(), nil, "")
	if err != nil {
		return rcaMapping{}, err
	}
	var response struct {
		Candidates []struct {
			rcaMapping
			ID       string   `json:"id"`
			OtherIDs []string `json:"other_ids"`
			Label    string   `json:"label"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return rcaMapping{}, fmt.Errorf("decode mapping candidates: %w", err)
	}
	for _, candidate := range response.Candidates {
		if candidate.ID == id || slices.Contains(candidate.OtherIDs, id) {
			if candidate.NodeID == "" {
				candidate.EntityName = clipBytes(candidate.Label, 256)
			}
			return candidate.rcaMapping, nil
		}
	}
	return rcaMapping{}, fmt.Errorf("mapping candidate %q was not found; it may have been decided since, its runs analyzed again, or it is of a run older than the 50 last analyzed: name its pair with --dependency instead", id)
}

// decideRCAMapping saves a decision about a pair as a revision of the pair's
// decision, or as its first. The approval of two that contradict each other is
// the one in force, so that is the one revised. named says that somebody gave the
// entity's name, which is then saved though the decision stays; a candidate's label
// is no reason to.
func (c *ApiClient) decideRCAMapping(ctx context.Context, scope url.Values, pair rcaMapping, named bool, expected int64, out io.Writer) error {
	// The controller lists decisions by the labels dependencies have now; an older
	// report gives another for the same one.
	pair.Dependency = rca.CanonicalDependency(pair.Dependency)
	rows, err := c.rcaDecisions(ctx, rcaMappingsRoute, scope)
	if err != nil {
		return err
	}
	var current *rcaMappingDecision
	var stored json.RawMessage
	for _, row := range rows {
		var decision rcaMappingDecision
		if err := json.Unmarshal(row, &decision); err != nil {
			return fmt.Errorf("decode mapping: %w", err)
		}
		if decision.Definition.samePair(pair) && (current == nil || decision.Definition.Decision == rca.MappingApproved && current.Definition.Decision != rca.MappingApproved) {
			current, stored = &decision, row
		}
	}
	request := map[string]any{"name": rcaMappingName(pair), "definition": pair}
	method, path := http.MethodPost, rcaMappingsRoute
	switch {
	case current == nil && expected > 0:
		return errors.New("the pair has no decision to revise; it may have been deleted since you read it")
	case current != nil && expected > 0 && expected != current.Revision:
		return fmt.Errorf("the decision is at revision %d, not %d; read it again before changing it", current.Revision, expected)
	case current != nil && current.Definition.Decision == pair.Decision && (!named || pair.EntityName == current.Definition.EntityName):
		return writeIndentedJSON(out, stored, "mapping response")
	case current != nil:
		if pair.EntityName == "" {
			pair.EntityName = current.Definition.EntityName
		}
		request["definition"], request["revision"] = pair, current.Revision
		// The decision's own name follows the entity's only where it was made of it.
		if !named || current.Name != rcaMappingName(current.Definition) {
			request["name"] = current.Name
		}
		method, path = http.MethodPut, rcaMappingsRoute+"/"+url.PathEscape(current.ID)
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	data, err := c.workflowRequest(ctx, method, path+"?"+scope.Encode(), bytes.NewReader(body), "application/json")
	if err != nil {
		return err
	}
	return writeIndentedJSON(out, data, "mapping response")
}

// rcaMappingName is what a decision about a pair is called.
func rcaMappingName(m rcaMapping) string {
	return clipBytes(m.Dependency+" is "+firstNonEmptyCLI(m.EntityName, m.NodeID, m.EntityID), 256)
}

// clipBytes cuts text to at most limit bytes, between characters.
func clipBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "")
}
