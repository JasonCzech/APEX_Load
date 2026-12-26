package api

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// TestRCACatalogTSIsFresh: the committed dashboard wording equals a fresh
// render.
func TestRCACatalogTSIsFresh(t *testing.T) {
	generated, err := GenerateRCACatalogTS()
	if err != nil {
		t.Fatal(err)
	}
	again, err := GenerateRCACatalogTS()
	if err != nil || !bytes.Equal(generated, again) {
		t.Fatalf("the generated catalog is not deterministic (%v)", err)
	}
	committed, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(RCACatalogTSPath)))
	if err != nil || !bytes.Equal(generated, committed) {
		t.Fatalf("%s is stale — run `go run ./cmd/rcacatalog` (%v)", RCACatalogTSPath, err)
	}
	for _, table := range rcaCatalogTables() {
		if len(table.entries) == 0 {
			t.Errorf("%s is empty", table.name)
		}
		for code, text := range table.entries {
			if strings.TrimSpace(code) == "" || strings.TrimSpace(text) == "" {
				t.Errorf("%s has %q: %q", table.name, code, text)
			}
		}
	}
}

func TestRCAEverySignatureHasItsOwnTitle(t *testing.T) {
	seen := map[string]string{}
	for _, s := range signatures.All() {
		if s.Title == "" || seen[s.Title] != "" {
			t.Errorf("signature %s has the title %q (also of %q)", s.Name, s.Title, seen[s.Title])
		}
		seen[s.Title] = s.Name
		if rcaSignatureTitle(s.Name) != s.Title {
			t.Errorf("signature %s reads %q", s.Name, rcaSignatureTitle(s.Name))
		}
	}
	if got := rcaSignatureTitle("some_new_cause"); got != "Some new cause" {
		t.Errorf("an unknown signature reads %q", got)
	}
}

// TestRCALimitationCodesReadAsWords: a code whose words are an abbreviation, or
// say what the engine did rather than what is missing, has a title of its own.
func TestRCALimitationCodesReadAsWords(t *testing.T) {
	declared := regexp.MustCompile(`(?m)^\s*(?:const )?[lL]imitation\w+\s*= "(\w+)"`)
	abbreviation := regexp.MustCompile(`(^|_)(api|cpu|fdr|gc|id|rtt|sla|slas|url|vuser)(_|$)`)
	jargon := regexp.MustCompile(`_(broad|capped|coarsened|cut|excluded|folded|keyword_only|omitted|rated|skipped|sparse|trimmed|uncalibrated|unenumerated|unjoined|unmeasured|unmodeled|unrecorded|widened)$`)
	codes := 0
	for _, pattern := range []string{"../rca/*.go", "*.go"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, match := range declared.FindAllStringSubmatch(string(raw), -1) {
				codes++
				if (abbreviation.MatchString(match[1]) || jargon.MatchString(match[1])) && rcaCodeTitles[match[1]] == "" {
					t.Errorf("%s: limitation %s has no title and reads %q", file, match[1], rcaHumanize(match[1]))
				}
			}
		}
	}
	if codes < 100 {
		t.Errorf("found only %d limitation codes", codes)
	}
}

// TestRCASeriesTitlesNameEverySeriesTheViewHolds: the response names each
// series, those inside the engine's phrases too, so the dashboard reads no ID.
func TestRCASeriesTitlesNameEverySeriesTheViewHolds(t *testing.T) {
	const listed, inPhrase = "monitor/dynatrace/dt/pool usage/c1520d84bec2", "imported/0f3c2a9e-1111-2222-3333-444455556666/host.cpu.usage/abcdef012345"
	titles := rcaSeriesTitles(&rca.Assessment{
		Anomalies:     []rca.Anomaly{{Series: "transaction/Checkout/p95_ms"}, {Series: "device/Pixel 8/janky_frames_pct"}},
		StateEvidence: []rca.StateEvidence{{Series: listed}},
		LoadResponse:  []rca.LoadResponse{{Series: "device_harness/http://lab:4723/hub_rtt_ms"}},
		Capacity:      []rca.Capacity{{Series: `action_dimensions/["Login","fast-3g","","action"]/p95_ms`}},
		Verdicts:      []rca.SymptomVerdicts{{Series: "browser_document/lcp/3fa9c1e0b2d4/p75"}},
		Limitations:   []rca.Limitation{{Code: rca.LimitationStateBoundUnknown, Detail: "not known: " + inPhrase + "; a decision settles it"}},
	})
	want := map[string]string{
		"transaction/Checkout/p95_ms":               "Checkout · p95 latency",
		"device/Pixel 8/janky_frames_pct":           "Pixel 8 · janky frames",
		"device_harness/http://lab:4723/hub_rtt_ms": "http://lab:4723 · device hub round trip",
		listed:   "pool usage · Dynatrace",
		inPhrase: "host.cpu.usage · imported dataset 0f3c2a9e",
		`action_dimensions/["Login","fast-3g","","action"]/p95_ms`: "Login · fast-3g · action · p95 latency",
		"browser_document/lcp/3fa9c1e0b2d4/p75":                    "LCP p75 · tuple 3fa9c1e0",
	}
	if len(titles) != len(want) {
		t.Errorf("titles %v", titles)
	}
	for id, title := range want {
		if titles[id] != title {
			t.Errorf("%s: %q, want %q", id, titles[id], title)
		}
	}
	for id, title := range map[string]string{
		"monitor/elasticsearch/es/search.latency/abcdef012345": "search.latency · Elasticsearch",
		"action/Login/error_rate":                              "Login · error rate",
		"dependency/http:api.shop.local/dns_ms":                "http:api.shop.local · DNS time",
		"transaction/Checkout/errors/timeout":                  "Checkout · timeouts",
		"transaction/Checkout/success_p95_ms":                  "Checkout · p95 latency of successes",
		"transaction/Checkout/phase_server_ms":                 "Checkout · mean server time",
		"dependency/http:pay/response_bytes":                   "http:pay · response size",
		"event/prom/checkout/target_down":                      "checkout · targets down",
		"dependency/jms_queue:shop/orders/messaging/age_ms":    "jms_queue:shop/orders · message age",
		"dependency/kafka_topic:orders/broker/billing/lag":     "kafka_topic:orders/billing · consumer lag at the broker",
		"broker/bus-1/orders/depth":                            "bus-1/orders · queue depth",
		"dependency/broker/server_ms":                          "broker · server time",
		"dependency/browser:cdn.shop.local/browser/total_ms":   "browser:cdn.shop.local · total time",
		"dependency/database:db.shop.local/database/query_ms":  "database:db.shop.local · query time",
		"event/browser/console_error":                          "browser · console errors",
		"generator/gen-1:7070/ephemeral_port_pct":              "gen-1:7070 · ephemeral ports in use",
		"generator/all generators/refused_requests_pct":        "all generators · requests refused by the generator",
		"event/continuity/failover":                            "continuity · controller failovers",
		"odd":                                                  "odd",
	} {
		if got := rcaSeriesTitle(id); got != title {
			t.Errorf("%s reads %q, want %q", id, got, title)
		}
	}
	if rcaSeriesTitles(nil) != nil {
		t.Error("titles without an assessment")
	}
}
