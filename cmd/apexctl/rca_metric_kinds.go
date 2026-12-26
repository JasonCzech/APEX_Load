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
	"reflect"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/jasonczech/apexload/pkg/metricsemantics"
)

const rcaMetricKindsUsage = `Usage:
  apexctl rca metric-kinds kinds
  apexctl rca metric-kinds list --project ID
  apexctl rca metric-kinds set --project ID --source ID --metric NAME --kind KIND
      [--polarity higher_is_worse|lower_is_worse] [--bound N] [--unit UNIT] [--revision N]
  apexctl rca metric-kinds delete --project ID --id ID --revision N

A decision says what one metric of a monitor source (or of an imported
dataset's source) measures, where its declaration or its name does not. For
Prometheus, --metric is the query's name and not its ID. kinds lists the kinds
there are; none makes the metric evidence of nothing. set
replaces the metric's decision when it has one, and --revision refuses if it
changed since you read it. The bound is the value the metric cannot pass, in
--unit or, without one, in the metric's own unit. A bound in another unit than
the metric is reported in is not used, and the analysis says so. A metric
reported without a unit takes the bound as given: give it on the metric's scale.
Analyze a run again to use a decision (apexctl rca analyze).

Common flags: --api URL --api-key KEY --bearer-token TOKEN`

const rcaMetricKindsRoute = "/api/v1/analysis/rca-metric-kinds"

// rcaMetricKind is what a metric measures, as the controller stores it.
type rcaMetricKind struct {
	SourceID string   `json:"source_id"`
	Metric   string   `json:"metric"`
	Kind     string   `json:"kind"`
	Polarity string   `json:"polarity,omitempty"`
	Bound    *float64 `json:"bound,omitempty"`
	Unit     string   `json:"unit,omitempty"`
}

type rcaMetricKindDecision struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	Revision   int64         `json:"revision"`
	Definition rcaMetricKind `json:"definition"`
}

func executeRCAMetricKindsCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, err := fmt.Fprintln(out, rcaMetricKindsUsage)
		return err
	}
	verb := args[0]
	flags := newAnalysisCLIFlags("rca metric-kinds " + verb)
	project := flags.set.String("project", "", "project ID")
	id := flags.set.String("id", "", "decision ID")
	revision := flags.set.Int64("revision", 0, "revision the decision was read at")
	var decision rcaMetricKind
	flags.set.StringVar(&decision.SourceID, "source", "", "monitor source ID, or an imported dataset's source")
	flags.set.StringVar(&decision.Metric, "metric", "", "metric name; for Prometheus, the query's name, not its ID")
	flags.set.StringVar(&decision.Kind, "kind", "", "what it measures (apexctl rca metric-kinds kinds)")
	flags.set.StringVar(&decision.Polarity, "polarity", "", "higher_is_worse or lower_is_worse; the kind's own when absent")
	flags.set.StringVar(&decision.Unit, "unit", "", "unit the bound is in, which must be the metric's if that has one; its own when absent")
	flags.set.Func("bound", "value the metric cannot pass", func(text string) error {
		bound, err := strconv.ParseFloat(text, 64)
		decision.Bound = &bound
		return err
	})
	if done, err := flags.parse(args[1:], rcaMetricKindsUsage, out); done || err != nil {
		return err
	}
	if verb == "kinds" {
		return writeRCAMetricKinds(out)
	}
	if strings.TrimSpace(*project) == "" {
		return fmt.Errorf("rca metric-kinds %s needs --project", verb)
	}
	if *revision < 0 {
		return errors.New("--revision must be positive")
	}
	switch verb {
	case "list", "delete":
		if decision != (rcaMetricKind{}) {
			return fmt.Errorf("rca metric-kinds %s does not take a decision", verb)
		}
		if verb == "delete" && (strings.TrimSpace(*id) == "" || *revision == 0) {
			return errors.New("rca metric-kinds delete needs --id and --revision")
		}
	case "set":
		if *id != "" {
			return errors.New("rca metric-kinds set takes --source and --metric, not --id")
		}
		if decision.SourceID == "" || decision.Metric == "" || decision.Kind == "" {
			return errors.New("rca metric-kinds set needs --source, --metric and --kind")
		}
		if _, known := metricsemantics.KindNamed(decision.Kind); !known {
			return fmt.Errorf("unknown kind %q; apexctl rca metric-kinds kinds lists them", decision.Kind)
		}
	default:
		return fmt.Errorf("unknown rca metric-kinds command %q (kinds, list, set or delete)", verb)
	}
	client, err := flags.client()
	if err != nil {
		return err
	}
	scope := url.Values{"project_id": {*project}}
	switch verb {
	case "list":
		decisions, err := client.rcaDecisions(ctx, rcaMetricKindsRoute, scope)
		if err != nil {
			return err
		}
		data, err := json.Marshal(decisions)
		if err != nil {
			return err
		}
		return writeIndentedJSON(out, data, "metric kinds response")
	case "delete":
		scope.Set("revision", strconv.FormatInt(*revision, 10))
		data, err := client.workflowRequest(ctx, http.MethodDelete, rcaMetricKindsRoute+"/"+url.PathEscape(*id)+"?"+scope.Encode(), nil, "")
		if err != nil {
			return err
		}
		return writeIndentedJSON(out, data, "metric kinds response")
	}
	return client.decideRCAMetricKind(ctx, scope, decision, *revision, out)
}

func writeRCAMetricKinds(out io.Writer) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "KIND\tMEASURES\tPOLARITY")
	for _, kind := range metricsemantics.Kinds() {
		polarity := kind.Polarity
		if kind.Name == metricsemantics.KindNone {
			polarity = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", kind.Name, kind.Label, polarity)
	}
	return w.Flush()
}

// decideRCAMetricKind saves what a metric measures as a revision of its
// decision, or as its first. Of two that name one metric the controller applies
// the one with the lowest ID, so that is the one revised.
func (c *ApiClient) decideRCAMetricKind(ctx context.Context, scope url.Values, decision rcaMetricKind, expected int64, out io.Writer) error {
	rows, err := c.rcaDecisions(ctx, rcaMetricKindsRoute, scope)
	if err != nil {
		return err
	}
	var current *rcaMetricKindDecision
	var stored json.RawMessage
	for _, row := range rows {
		var read rcaMetricKindDecision
		if err := json.Unmarshal(row, &read); err != nil {
			return fmt.Errorf("decode metric kind: %w", err)
		}
		if read.Definition.SourceID == decision.SourceID && read.Definition.Metric == decision.Metric && (current == nil || read.ID < current.ID) {
			current, stored = &read, row
		}
	}
	request := map[string]any{"name": clipBytes(decision.Metric+" of "+decision.SourceID, 256), "definition": decision}
	method, path := http.MethodPost, rcaMetricKindsRoute
	switch {
	case current == nil && expected > 0:
		return errors.New("the metric has no decision to revise; it may have been deleted since you read it")
	case current != nil && expected > 0 && expected != current.Revision:
		return fmt.Errorf("the decision is at revision %d, not %d; read it again before changing it", current.Revision, expected)
	case current != nil && reflect.DeepEqual(current.Definition, decision):
		return writeIndentedJSON(out, stored, "metric kinds response")
	case current != nil:
		request["name"], request["revision"] = current.Name, current.Revision
		method, path = http.MethodPut, rcaMetricKindsRoute+"/"+url.PathEscape(current.ID)
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	data, err := c.workflowRequest(ctx, method, path+"?"+scope.Encode(), bytes.NewReader(body), "application/json")
	if err != nil {
		return err
	}
	return writeIndentedJSON(out, data, "metric kinds response")
}
