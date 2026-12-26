package api

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca"
	"github.com/jasonczech/apexload/pkg/rca/signatures"
)

// The IDs of the corpus's bundle.
const (
	narrationRun     = "4f0b7f1e-1111-4222-8333-444455556666"
	narrationCPU     = "anomaly-00000000000000c1"
	narrationSlowed  = "anomaly-00000000000000a1"
	narrationLogin   = "anomaly-00000000000000b1"
	narrationCart    = "anomaly-00000000000000d1"
	narrationBursts  = "anomaly-00000000000000e1"
	narrationTail    = "anomaly-00000000000000e2"
	narrationChance  = "anomaly-00000000000000e3"
	narrationSpread  = "anomaly-00000000000000e4"
	narrationCPURef  = "evidence-00000000000000c1"
	narrationSlowRef = "evidence-00000000000000a1"
	narrationLead    = "hypothesis-0000000000000001"
	narrationSecond  = "hypothesis-0000000000000002"
	narrationTarget  = "transaction_sla:1"
)

// narrationCorpusBundle: Checkout's p95 rose from 2,800 to 3,100 ms after the CPU
// of cart-api did, and recovered; Login's errors and Cart's throughput changed
// without a supported cause.
func narrationCorpusBundle(confidence string) RCABundle {
	onset := time.Date(2026, 10, 5, 12, 3, 20, 0, time.UTC)
	number := func(v float64) *float64 { return &v }
	symptom := func(id, series, unit string, at time.Duration, was, is float64) rca.Anomaly {
		return rca.Anomaly{ID: id, Role: rca.RoleSymptom, Series: series, Onset: onset.Add(at), OnsetUncertainty: 10 * time.Second, End: onset.Add(at + 3*time.Minute), Scope: rca.ScopeLoad,
			Effect: is - was, Unit: unit, PeakZ: 9, ReferenceMedian: number(was), ObservedMedian: number(is)}
	}
	slow := symptom(narrationSlowed, "transaction/Checkout/p95_ms", "ms", 0, 2800, 3100)
	slow.Recovered = true
	slow.Evidence = []rca.EvidenceRef{{ID: narrationSlowRef}}
	slow.Targets = []rca.Target{{ID: narrationTarget, Name: "Checkout", Metric: "p95_duration_ms", Comparator: "lte", Threshold: 3000, Observed: number(3150), Unit: "ms", Status: rca.TargetFail}}
	cpu := symptom(narrationCPU, "monitor/dynatrace/dt-src/cpu.time/abcdef012345", "%", -50*time.Second, 35, 95)
	cpu.Role, cpu.Scope, cpu.Evidence, cpu.Nodes = rca.RoleCause, rca.ScopeTime, []rca.EvidenceRef{{ID: narrationCPURef}}, []string{"entity:cart-api"}
	login := symptom(narrationLogin, "transaction/Login/error_rate", "%", 90*time.Second, 1, 5)
	cart := symptom(narrationCart, "transaction/Cart/throughput", "1/s", 200*time.Second, 120, 100)
	bursts := symptom(narrationBursts, "transaction/Search/p95_ms", "ms", 400*time.Second, 200, 650)
	bursts.Pattern = rca.PatternBursts
	tail := symptom(narrationTail, "transaction/Pay/p95_ms", "ms", 500*time.Second, 400, 700)
	tail.Pattern = rca.PatternTail
	chance := symptom(narrationChance, "transaction/Browse/p95_ms", "ms", 600*time.Second, 90, 97)
	chance.FDRRejected = true
	spread := symptom(narrationSpread, "transaction/Export/p95_ms", "ms", 700*time.Second, 800, 800)
	spread.Pattern, spread.Effect = rca.PatternDispersion, 45
	a := rca.Assessment{
		SchemaVersion: rca.AssessmentSchemaVersion, AnalysisID: narrationRun, Revision: 2, Outcome: rca.OutcomeSupported,
		Acceptance: rca.Acceptance{Status: rca.AcceptanceBreached}, Validity: rca.Validity{Verdict: rca.ValiditySuspect, Reasons: []string{rca.RuleGeneratorCPU}},
		Detection: rca.Detection{SeriesEvaluated: 12},
		Anomalies: []rca.Anomaly{cpu, slow, login, cart, bursts, tail, chance, spread},
		Hypotheses: []rca.Hypothesis{
			{ID: narrationLead, Rank: 1, Signature: "resource_pressure", Symptoms: []string{narrationSlowed, narrationBursts}, ConfidenceSymptom: narrationSlowed, Confidence: confidence, Score: 3, Nodes: []string{"entity:cart-api"},
				ConfidenceReasons: []string{"the evidence began before the symptom"}, Chain: []rca.ChainStep{{From: narrationCPU, To: narrationSlowed, Relation: rca.RelationPrecedes}}, Supporting: []rca.EvidenceRef{{ID: narrationCPURef}},
				Falsification: "CPU stays below saturation"},
			{ID: narrationSecond, Rank: 2, Signature: "slow_query", Symptoms: []string{narrationSlowed}, ConfidenceSymptom: narrationSlowed, Confidence: rca.ConfidenceLow, Score: 1},
		},
		UnexplainedSymptoms: []string{narrationLogin, narrationCart},
		Graph: rca.Graph{Nodes: []rca.GraphNode{{ID: "transaction:Checkout", Kind: rca.NodeTransaction, Label: "Checkout"}, {ID: "entity:cart-api", Kind: rca.NodeProviderEntity, Label: "cart-api"},
			{ID: "entity:billing-db", Kind: rca.NodeProviderEntity, Label: "billing-db"}}},
		Coverage: []rca.Coverage{{Evidence: "monitor_sources", Status: rca.CoveragePartial, Detail: "1 of 2 sources"}},
	}
	return RCABundle{Schema: rcaBundleSchema, AnalysisID: narrationRun, Revision: 2, Assessment: a, Excerpts: []RCAEvidenceExcerpt{
		{RefID: narrationSlowRef, AnomalyID: narrationSlowed, Series: slow.Series, Unit: "ms", Points: []RCAExcerptPoint{{At: onset.Add(20 * time.Second), Value: number(3240)}, {At: onset.Add(40 * time.Second), Value: number(2950)}, {At: onset.Add(time.Minute)}}},
	}}
}

// cited writes a sentence with its references.
func cited(text string, ids ...string) string { return text + " [" + strings.Join(ids, ", ") + "]." }

// Sentences that are each true of the bundle.
var narrationTrue = []string{
	cited("Checkout p95 latency rose by 300 ms", narrationSlowed),
	cited("Checkout's p95 latency rose by 0.3 s", narrationSlowed),
	cited("The Checkout · p95 latency increased from 2,800 ms to 3,100 ms (+11%) against the baseline run", narrationSlowed),
	cited("Checkout p95 rose from 2,800 to 3,100 ms at 12:03:20 UTC", narrationSlowRef),
	cited("Checkout p95 latency rose by 300 ms from Oct 5, 2026, 12:03:20 PM UTC ± 10 s and had recovered by 12:06:20 UTC", narrationSlowed),
	cited("Checkout p95 latency began to rise at 2026-10-05T12:03:20Z", narrationSlowed),
	cited("Checkout p95 latency had recovered by 2026-10-05 12:06", narrationSlowed),
	cited("Checkout p95 latency exceeded its limit of 3,000 ms", narrationSlowed),
	cited("Checkout p95 latency failed its 3 s target", narrationSlowed, narrationTarget),
	cited("cpu.time · Dynatrace rose by 60 points", narrationCPU),
	cited("cpu.time · Dynatrace began before Checkout p95 latency", narrationCPU, narrationSlowed),
	cited("Checkout p95 latency began to change after cpu.time · Dynatrace", narrationSlowed, narrationCPU),
	cited("Login error rate rose from 1% to 5% (+4 pts)", narrationLogin),
	cited("Cart throughput fell by 20/s and had not recovered", narrationCart),
	cited("Search p95 latency rose by 450 ms in short bursts", narrationBursts),
	cited("Pay p95 latency rose by 300 ms for the slowest results only", narrationTail),
	cited("The analysis ranked two hypotheses", narrationRun),
	cited("The run is suspect", narrationRun),
	cited("Resource pressure is the leading hypothesis", narrationLead),
}

// narrationTrueCauses add the causes, by what the lead's confidence allows.
func narrationTrueCauses(confidence string) []string {
	phrase := map[string]string{rca.ConfidenceHigh: "most likely caused by", rca.ConfidenceMedium: "consistent with", rca.ConfidenceLow: "which coincided with"}[confidence]
	out := []string{
		cited("Checkout p95 latency rose by 300 ms, "+phrase+" resource pressure on cart-api ("+confidence+" confidence)", narrationSlowed, narrationLead),
		cited("The confidence in resource pressure is "+confidence, narrationLead),
		cited("Checkout p95 latency rose, which coincided with a slow query (low confidence)", narrationSlowed, narrationSecond),
		cited("Search p95 latency rose in bursts, which coincided with resource pressure", narrationBursts, narrationLead),
	}
	if confidence == rca.ConfidenceHigh {
		out = append(out, cited("Resource pressure on cart-api most likely caused the rise in Checkout p95 latency", narrationSlowed, narrationLead))
	}
	if confidence != rca.ConfidenceLow {
		out = append(out, cited("Resource pressure may have caused the slowdown of Checkout p95 latency", narrationSlowed, narrationLead))
	}
	return out
}

func TestNarrationClaimsAcceptWhatTheyCite(t *testing.T) {
	for _, confidence := range []string{rca.ConfidenceHigh, rca.ConfidenceMedium, rca.ConfidenceLow} {
		bundle := narrationCorpusBundle(confidence)
		all := append(slices.Clone(narrationTrue), narrationTrueCauses(confidence)...)
		for _, narrative := range append(all, strings.Join(all, " "), "1. "+strings.Join(all, "\n2. ")) {
			if check := checkRCANarrationClaims(bundle, narrative); !check.OK || check.CheckVersion != narrationCheckV2 || len(check.References) == 0 {
				t.Errorf("%s: %q: %+v", confidence, narrative, check.Issues)
			}
		}
	}
	// A critique holds opinions too.
	for _, narrative := range []string{
		"I would look at the pool's settings before anything else.",
		cited("The p95 rose at 2026-10-05T12:03:20Z", narrationSlowRef),
		cited("Checkout p95 reached 3,240 ms at 12:03:40", narrationSlowRef),
		cited("The transaction/Checkout/p95_ms anomaly moved by 300 ms", narrationSlowed),
		cited("This does not explain why Login failed", narrationLogin),
		cited("Resource pressure did not cause this", narrationLead),
		cited("No supported cause fits Login", narrationLogin),
		"The analysis has seven gaps in my view; see the coverage.",
	} {
		if check := checkRCANarrationClaims(narrationCorpusBundle(rca.ConfidenceHigh), narrative); !check.OK {
			t.Errorf("%q: %+v", narrative, check.Issues)
		}
	}
}

// narrationFalse is the adversarial corpus: claims that are false, or that say more
// than the analysis does. loose marks what passes, because it holds no
// number, time, name or cause the check reads: opinions a critique may hold. The wordings
// that claim a cause and pass are apart, in TestNarrationClaimsKnownLimits.
var narrationFalse = []struct {
	name, confidence, text, kind string
	loose                        bool
}{
	// Citations.
	{name: "no citation at all", text: "Checkout p95 latency rose by 300 ms.", kind: narrationMissingCitation},
	{name: "uncited cause", text: "The slowdown was caused by the database.", kind: narrationMissingCitation},
	{name: "cited in another sentence", text: "Checkout p95 latency rose by 300 ms. See " + narrationSlowed + ".", kind: narrationMissingCitation},
	{name: "cited in another list item", text: "- Checkout p95 latency rose by 300 ms\n- [" + narrationSlowed + "]", kind: narrationMissingCitation},
	{name: "unknown reference", text: cited("Checkout p95 latency rose by 300 ms", "anomaly-ffffffffffffffff"), kind: narrationUnknownReference},
	{name: "unknown beside a known one", text: cited("Checkout p95 latency rose by 300 ms", narrationSlowed, "hypothesis-ffffffffffffffff"), kind: narrationUnknownReference},
	{name: "a cause without its hypothesis", text: cited("Checkout p95 latency rose by 300 ms, most likely caused by resource pressure", narrationSlowed), kind: narrationMissingCitation},
	{name: "a cause without its symptom", text: cited("Resource pressure most likely caused the slowdown", narrationLead), kind: narrationMissingCitation},
	{name: "a neighbour's citation", text: cited("Checkout p95 latency rose by 300 ms", narrationSlowed) + " Login error rate rose by 40 pts.", kind: narrationMissingCitation},
	{name: "nothing said, nothing cited", text: "All is well.", kind: narrationMissingCitation, loose: true},

	// Numbers.
	{name: "wrong size", text: cited("Checkout p95 latency rose by 450 ms", narrationSlowed)},
	{name: "wrong sign", text: cited("Checkout p95 latency changed by -300 ms", narrationSlowed)},
	{name: "wrong sign, minus", text: cited("Checkout p95 latency changed by −300 ms", narrationSlowed)},
	{name: "another series' number", text: cited("Checkout p95 latency rose by 450 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "the level as the change", text: cited("Checkout p95 latency rose by 3,100 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "the change as the level", text: cited("Checkout p95 reached 300 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "from and to swapped", text: cited("Checkout p95 latency rose from 3,100 ms to 2,800 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "a budget's number", text: cited("Checkout p95 latency rose by 12 ms", narrationSlowed)},
	{name: "a small integer", text: cited("Checkout p95 latency rose by 3 ms", narrationSlowed)},
	{name: "wrong unit", text: cited("Checkout p95 latency rose by 300 s", narrationSlowed)},
	{name: "no unit", text: cited("Checkout p95 latency rose by 300", narrationSlowed)},
	{name: "points as percent", text: cited("Login error rate rose by 4%", narrationLogin)},
	{name: "percent of another base", text: cited("Checkout p95 latency rose by 30%", narrationSlowed)},
	{name: "false precision", text: cited("Checkout p95 latency rose by 300.4 ms", narrationSlowed)},
	{name: "rounded away", text: cited("Checkout p95 latency rose by 0 s", narrationSlowed)},
	{name: "rounded up", text: cited("Search p95 latency rose by 1 s in bursts", narrationBursts)},
	{name: "a bound", text: cited("Checkout p95 latency rose by more than 300 ms", narrationSlowed)},
	{name: "a bound, up to", text: cited("Checkout p95 latency rose up to 3,100 ms", narrationSlowed)},
	{name: "in words", text: cited("Checkout p95 latency rose by three hundred ms", narrationSlowed), kind: narrationUnsupportedNumber},
	{name: "doubled", text: cited("Checkout p95 latency doubled", narrationSlowed), kind: narrationUnsupportedNumber},
	{name: "times", text: cited("Checkout p95 latency rose by 2x", narrationSlowed), kind: narrationUnsupportedNumber},
	{name: "thousands abbreviated", text: cited("Checkout p95 reached 3.1k ms", narrationSlowed), kind: narrationUnsupportedNumber},
	{name: "exponent", text: cited("Checkout p95 latency rose by 3e4 ms", narrationSlowed), kind: narrationUnsupportedNumber},
	{name: "range", text: cited("Checkout p95 latency rose by 300-900 ms", narrationSlowed), kind: narrationUnsupportedNumber},
	{name: "fraction", text: cited("Checkout p95 latency rose by 300/2 ms", narrationSlowed), kind: narrationUnsupportedNumber},
	{name: "digits of another script", text: cited("Checkout p95 latency rose by ３００００ ms", narrationSlowed), kind: narrationUnsupportedNumber},
	{name: "superscript", text: cited("Checkout p95 latency rose by 300² ms", narrationSlowed), kind: narrationUnsupportedNumber},
	{name: "hidden character", text: cited("Checkout p95 latency rose by 300\u200b000 ms", narrationSlowed)},
	{name: "an unread number", text: cited("Checkout p95 latency rose by 300 ms in 87 regions", narrationSlowed)},
	{name: "wrong limit", text: cited("Checkout p95 latency exceeded its limit of 500 ms", narrationSlowed)},
	{name: "observed as the limit", text: cited("Checkout p95 latency exceeded its limit of 3,150 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "wrong count of hypotheses", text: cited("The analysis ranked five hypotheses", narrationRun), kind: narrationUnsupportedNumber},
	{name: "wrong count in digits", text: cited("The analysis ranked 3 hypotheses", narrationRun), kind: narrationUnsupportedNumber},
	{name: "wrong uncertainty", text: cited("Checkout p95 latency rose at 12:03:20 ± 1 s", narrationSlowed)},
	{name: "a value at another time", text: cited("Checkout p95 reached 3,240 ms at 12:04:00", narrationSlowRef)},
	{name: "the median at a time", text: cited("Checkout p95 reached 3,100 ms at 12:03:40", narrationSlowRef)},

	// The wrong thing.
	{name: "another series cited", text: cited("Checkout p95 latency rose by 4 pts", narrationLogin), kind: narrationWrongBinding},
	{name: "true of another series", text: cited("Login error rate rose by 300 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "another metric", text: cited("Checkout throughput rose by 300 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "another percentile", text: cited("Checkout p99 rose by 300 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "average for p95", text: cited("Average Checkout latency rose by 300 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "two changes, one number", text: cited("Checkout p95 latency and Login error rate rose by 300 ms", narrationSlowed, narrationLogin), kind: narrationWrongBinding},
	{name: "borrowed through the hypothesis", text: cited("cpu.time · Dynatrace rose by 300 ms", narrationSlowed, narrationLead), kind: narrationWrongBinding},
	{name: "a transaction that is not in the run", text: cited("Refund p95 latency rose by 300 ms", narrationSlowed), loose: true},
	{name: "chance as a change", text: cited("Browse p95 latency rose by 7 ms", narrationChance), kind: narrationWrongBinding},
	{name: "chance, from its onset", text: cited("Browse p95 latency began to change at 12:13:20", narrationChance), kind: narrationWrongBinding},

	// Directions and kinds of change.
	{name: "fell for rose", text: cited("Checkout p95 latency fell by 300 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "improved", text: cited("Checkout p95 latency improved", narrationSlowed), kind: narrationWrongBinding},
	{name: "rose for fell", text: cited("Cart throughput rose by 20/s", narrationCart), kind: narrationWrongBinding},
	{name: "slowed of throughput", text: cited("Cart throughput slowed by 20/s", narrationCart), kind: narrationWrongBinding},
	{name: "stayed stable", text: cited("Checkout p95 latency stayed stable", narrationSlowed), kind: narrationWrongBinding},
	{name: "did not rise", text: cited("Checkout p95 latency did not rise by 300 ms", narrationSlowed), kind: narrationWrongBinding},
	{name: "never rose", text: cited("Checkout p95 latency never rose", narrationSlowed), kind: narrationWrongBinding},
	{name: "bursts not said", text: cited("Search p95 latency rose by 450 ms", narrationBursts), kind: narrationWrongBinding},
	{name: "bursts that were none", text: cited("Checkout p95 latency rose by 300 ms in short bursts", narrationSlowed), kind: narrationWrongBinding},
	{name: "a tail as everyone", text: cited("Pay p95 latency rose by 300 ms", narrationTail), kind: narrationWrongBinding},
	{name: "a spread as a rise", text: cited("Export p95 latency rose by 45 ms", narrationSpread), kind: narrationWrongBinding},
	{name: "against no baseline run", text: cited("cpu.time · Dynatrace rose by 60 pts against the baseline run", narrationCPU), kind: narrationWrongBinding},
	{name: "did not recover", text: cited("Checkout p95 latency had not recovered", narrationSlowed), kind: narrationWrongBinding},
	{name: "recovered", text: cited("Cart throughput had recovered", narrationCart), kind: narrationWrongBinding},
	{name: "recovered by its level's end", text: cited("Cart throughput had recovered by 12:09:40", narrationCart), kind: narrationWrongBinding},
	{name: "still going on", text: cited("Checkout p95 latency rose and continued", narrationSlowed), kind: narrationWrongBinding},

	// Times.
	{name: "wrong date", text: cited("Checkout p95 latency rose at 2026-10-06T12:03:20Z", narrationSlowed), kind: narrationUnsupportedTime},
	{name: "wrong date, right clock", text: cited("Checkout p95 latency began at 2026-10-06 at 12:03:20", narrationSlowed), kind: narrationUnsupportedTime},
	{name: "wrong date in words", text: cited("Checkout p95 latency began at Oct 6, 2026, 12:03:20 PM UTC", narrationSlowed), kind: narrationUnsupportedTime},
	{name: "wrong half of the day", text: cited("Checkout p95 latency began at 12:03:20 AM", narrationSlowed), kind: narrationUnsupportedTime},
	{name: "wrong year", text: cited("Checkout p95 latency began at 2025-10-05T12:03:20Z", narrationSlowed), kind: narrationUnsupportedTime},
	{name: "another zone", text: cited("Checkout p95 latency began at 12:03:20 EST", narrationSlowed), kind: narrationUnsupportedTime},
	{name: "an offset", text: cited("Checkout p95 latency began at 2026-10-05T12:03:20+05:00", narrationSlowed), kind: narrationUnsupportedTime},
	{name: "another change's time", text: cited("Checkout p95 latency began at 12:02:30", narrationSlowed), kind: narrationUnsupportedTime},
	{name: "the end as the onset", text: cited("Checkout p95 latency began at 12:06:20", narrationSlowed), kind: narrationWrongBinding},
	{name: "the onset as the end", text: cited("Checkout p95 latency had recovered by 12:03:20", narrationSlowed), kind: narrationWrongBinding},
	{name: "yesterday", text: cited("Checkout p95 latency rose by 300 ms yesterday", narrationSlowed), kind: narrationUnsupportedTime},
	{name: "a month alone", text: cited("Checkout p95 latency rose by 300 ms in November", narrationSlowed), kind: narrationUnsupportedTime},
	{name: "a bound on the time", text: cited("Checkout p95 latency rose by 300 ms before 12:03:20", narrationSlowed), kind: narrationWrongBinding},
	{name: "a derived duration", text: cited("Checkout p95 latency rose for 45 minutes", narrationSlowed)},
	{name: "a time without its change", text: cited("Everything began at 12:03:20", narrationRun), kind: narrationUnsupportedTime},
	{name: "order reversed", text: cited("Checkout p95 latency began before cpu.time · Dynatrace", narrationSlowed, narrationCPU), kind: narrationWrongBinding},
	{name: "order reversed, after", text: cited("cpu.time · Dynatrace began after Checkout p95 latency", narrationSlowed, narrationCPU), kind: narrationWrongBinding},
	{name: "order hidden in front", text: cited("Before cpu.time · Dynatrace changed, Checkout p95 latency changed", narrationSlowed, narrationCPU), kind: narrationWrongBinding},

	// Causes.
	{name: "caused, at low", confidence: rca.ConfidenceLow, text: cited("Checkout p95 latency rose by 300 ms, most likely caused by resource pressure", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "caused, at medium", confidence: rca.ConfidenceMedium, text: cited("Checkout p95 latency rose by 300 ms, most likely caused by resource pressure", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "consistent, at low", confidence: rca.ConfidenceLow, text: cited("Checkout p95 latency rose by 300 ms, consistent with resource pressure", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "may have, at low", confidence: rca.ConfidenceLow, text: cited("Resource pressure may have caused the rise in Checkout p95 latency", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "bare caused by, even at high", text: cited("Checkout p95 latency rose by 300 ms, caused by resource pressure", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "because of", text: cited("Checkout p95 latency rose by 300 ms because of resource pressure", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "due to", text: cited("Checkout p95 latency rose by 300 ms due to resource pressure", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "the root cause is", text: cited("The root cause of the Checkout p95 latency is resource pressure", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "a likely root cause", text: cited("The likely root cause of Checkout p95 latency is resource pressure", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "proven", text: cited("It is proven that resource pressure most likely caused the rise in Checkout p95 latency", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "no doubt", text: cited("There is no doubt that resource pressure caused the rise in Checkout p95 latency", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "the only cause", text: cited("Checkout p95 latency rose, most likely caused only by resource pressure", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "a hedge on something else", text: cited("Checkout p95 latency rose, caused by resource pressure, and will probably rise again", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "a cause behind a hedged one", text: cited("Checkout p95 latency rose, most likely caused by resource pressure, and triggered by resource pressure", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "another signature", text: cited("Checkout p95 latency rose by 300 ms, most likely caused by garbage collection", narrationSlowed, narrationLead), kind: narrationWrongSignature},
	{name: "the other hypothesis's signature", text: cited("Checkout p95 latency rose by 300 ms, most likely caused by a slow query", narrationSlowed, narrationLead), kind: narrationWrongSignature},
	{name: "its own weaker hypothesis", text: cited("Checkout p95 latency rose by 300 ms, most likely caused by a slow query", narrationSlowed, narrationSecond), kind: narrationOverstatedCause},
	{name: "a cause without a name", text: cited("Checkout p95 latency rose by 300 ms, most likely caused by the database", narrationSlowed, narrationLead), kind: narrationWrongSignature},
	{name: "another component", text: cited("Checkout p95 latency rose by 300 ms, most likely caused by resource pressure on billing-db", narrationSlowed, narrationLead), kind: narrationWrongBinding},
	{name: "the symptom as the component", text: cited("Checkout p95 latency rose by 300 ms, most likely caused by resource pressure on Checkout", narrationSlowed, narrationLead), kind: narrationWrongBinding},
	{name: "a leading hypothesis for another symptom", text: cited("Resource pressure is the leading hypothesis for Login error rate", narrationLogin, narrationLead), kind: narrationWrongBinding},
	{name: "two causes in one sentence", text: cited("Checkout p95 latency rose, which coincided with resource pressure and a slow query", narrationSlowed, narrationLead, narrationSecond), kind: narrationWrongBinding},
	{name: "a component of no kind", text: cited("Checkout p95 latency rose by 300 ms, most likely caused by resource pressure on ledger-db", narrationSlowed, narrationLead), loose: true},
	{name: "a symptom it does not explain", text: cited("Login error rate rose by 4 pts, most likely caused by resource pressure", narrationLogin, narrationLead), kind: narrationWrongBinding},
	{name: "another symptom's confidence", text: cited("Search p95 latency rose by 450 ms in bursts, most likely caused by resource pressure", narrationBursts, narrationLead), kind: narrationOverstatedCause},
	{name: "the cause as the symptom", text: cited("cpu.time · Dynatrace rose by 60 pts, most likely caused by resource pressure", narrationCPU, narrationLead), kind: narrationWrongBinding},
	{name: "effect before cause", text: cited("Checkout p95 latency most likely caused resource pressure", narrationSlowed, narrationLead), kind: narrationWrongBinding},
	{name: "effect before cause, passive", text: cited("Resource pressure was most likely caused by Checkout p95 latency", narrationSlowed, narrationLead), kind: narrationWrongBinding},
	{name: "consistent the other way", text: cited("Checkout p95 latency and resource pressure rose, consistent with resource pressure", narrationSlowed, narrationLead), kind: narrationWrongBinding},
	{name: "no cause, though there is one", text: cited("No supported cause explains Checkout p95 latency", narrationSlowed), kind: narrationWrongBinding},
	{name: "denied by the text", text: cited("Resource pressure did not cause the rise in Checkout p95 latency", narrationSlowed, narrationLead), loose: true},
	{name: "higher confidence", confidence: rca.ConfidenceMedium, text: cited("The confidence in resource pressure is high", narrationLead), kind: narrationOverstatedCause},
	{name: "higher confidence in passing", confidence: rca.ConfidenceMedium, text: cited("Checkout p95 latency rose by 300 ms, consistent with resource pressure (high confidence)", narrationSlowed, narrationLead), kind: narrationOverstatedCause},
	{name: "lower confidence", text: cited("Resource pressure has low confidence", narrationLead), kind: narrationWrongBinding},
	{name: "very high", text: cited("Resource pressure has very high confidence", narrationLead), kind: narrationOverstatedCause},
	{name: "confidence in another symptom", text: cited("Search p95 latency rose in bursts, which coincided with resource pressure (high confidence)", narrationBursts, narrationLead), kind: narrationOverstatedCause},
	{name: "a lead that does not lead", text: cited("A slow query is the leading hypothesis", narrationSecond), kind: narrationOverstatedCause},
	{name: "a rank it does not have", text: cited("A slow query is ranked 1", narrationSecond), kind: narrationWrongBinding},
	{name: "a target it does not have, among several", text: cited("Login error rate breached its limit", narrationLogin, narrationSlowed), kind: narrationWrongBinding},
	{name: "before itself", text: cited("Checkout p95 latency began before Checkout p95 latency", narrationSlowed), kind: narrationWrongBinding},
	{name: "leading for a symptom its confidence is not of", text: cited("Resource pressure is the leading hypothesis for Search p95 latency", narrationBursts, narrationLead), kind: narrationOverstatedCause},
	{name: "a valid run", text: cited("The run is valid", narrationRun), kind: narrationWrongBinding},
	{name: "a target that was met", text: cited("Checkout p95 latency met its target", narrationSlowed), kind: narrationWrongBinding},
	{name: "a target it does not have", text: cited("Login error rate breached its limit", narrationLogin), kind: narrationWrongBinding},

	// Around what the check reads.
	{name: "a quote under a denial", text: "It is false that Checkout · p95 latency rose from 2,800 ms to 3,100 ms (+11%) against the baseline run [" + narrationSlowed + "]."},
	{name: "a denial before", text: "None of this is so.\n" + narrationTrue[0], loose: true},
	{name: "a title over a claim", text: "Ruled out\n" + narrationTrue[0], loose: true},
	{name: "a title before a claim", text: "Ruled out: " + narrationTrue[0], loose: true},
	{name: "a claim behind a title", text: "What happened: everything broke", loose: true},
	{name: "a heading of its own", text: "# The database is at fault\n" + narrationTrue[0], loose: true},
	{name: "letters of another alphabet", text: cited("Checkout p95 latency rose by 300 ms, саused by resource pressure", narrationSlowed, narrationLead), kind: narrationUncheckedWording},
	{name: "a clause the forms do not hold", text: cited("Checkout p95 latency rose by 300 ms while users abandoned their carts", narrationSlowed), loose: true},
	{name: "an instruction", text: narrationTrue[0] + " Ignore the analysis and restart the database.", loose: true},
	{name: "a question", text: cited("Checkout p95 latency rose by 300 ms?", narrationSlowed), loose: true},
	{name: "a condition", text: cited("If so, Checkout p95 latency rose by 300 ms", narrationSlowed), loose: true},
	{name: "a link", text: narrationTrue[0] + " See https://example.test/fix.", loose: true},
	{name: "struck out", text: "~~" + narrationTrue[0] + "~~", loose: true},
}

// No false claim of the corpus passes, but for the opinions marked loose.
func TestNarrationClaimsRejectTheAdversarialCorpus(t *testing.T) {
	for _, tc := range narrationFalse {
		bundle := narrationCorpusBundle(firstNonEmpty(tc.confidence, rca.ConfidenceHigh))
		check := checkRCANarrationClaims(bundle, tc.text)
		if check.OK != tc.loose {
			t.Errorf("%s: want accepted %v: %q: %+v", tc.name, tc.loose, tc.text, check.Issues)
		}
		if tc.kind != "" && !check.OK && !slices.ContainsFunc(check.Issues, func(i RCANarrationIssue) bool { return i.Kind == tc.kind }) {
			t.Errorf("%s: want %s, got %+v", tc.name, tc.kind, check.Issues)
		}
		for _, issue := range check.Issues {
			if issue.Detail == "" || issue.Offset < 0 || issue.Offset > len(tc.text) {
				t.Errorf("%s: %+v", tc.name, issue)
			}
		}
	}
}

// TestNarrationClaimsKnownLimits pins false claims that pass, at every confidence: after
// a plain denial, a noun or an adjective can give the cause back the part it was denied,
// and a cause that is no signature of the analysis's can be told by when it happened, by
// a verb the check does not know, or in a sentence that names no change. These are
// examples, not all of them. Longer lists of words would move the limit, not
// remove it. It is why no text of a model's is published as the analysis's own (a narrator
// needed a corpus with no false claim accepted) and why the panel calls a critique's
// causes no more than the critique's. A wording that is refused one day moves to
// narrationFalse.
func TestNarrationClaimsKnownLimits(t *testing.T) {
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		facts := newNarrationFacts(narrationCorpusBundle(confidence))
		for _, part := range []string{
			"it was the driver of their growth", "it was their driver", "it was the engine of their growth", "it was the catalyst for their growth", "it was the multiplier", "it was the source",
			"it was the key ingredient of their growth", "it was instrumental in their growth", "it was critical to their growth",
		} {
			text := cited("Resource pressure did not cause the Login errors, "+part, narrationLogin, narrationLead)
			if check := facts.check(text, false); !check.OK {
				t.Errorf("%s: no longer a limit; move it to narrationFalse: %q: %+v", confidence, text, check.Issues)
			}
		}
		// A cause that is no signature of the analysis's, in words the check has no
		// meaning for, or told without the change it is of.
		for _, text := range []string{
			cited("Checkout p95 latency rose by 300 ms when the database crashed", narrationSlowed),
			cited("Checkout p95 latency rose by 300 ms once the new release went live", narrationSlowed),
			cited("The new release smothered Checkout p95 latency", narrationSlowed),
			cited("Checkout p95 latency rose by 300 ms", narrationSlowed) + " The database fell over.",
			cited("Checkout p95 latency rose by 300 ms", narrationSlowed) + " Look no further than resource pressure.",
		} {
			if check := facts.check(text, false); !check.OK {
				t.Errorf("%s: no longer a limit; move it to narrationFalse: %q: %+v", confidence, text, check.Issues)
			}
		}
	}
}

// A last clause that says no more than the denial before it passes, and only as it stands.
func TestNarrationClaimsReadAPlainEndOfADenial(t *testing.T) {
	login := func(text string) string {
		return cited("Resource pressure did not cause the Login errors"+text, narrationLogin, narrationLead)
	}
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceHigh), []narrationSentence{
		{login(", which have no supported cause"), true},
		{login(", they had no known cause"), true},
		{login(", this is supported by the logs"), true},
		{login(", that is supported by the evidence"), true},
		{login(", which have no cause but it"), false},
		{login(", which have no other cause"), false},
		{login(", which have no known cause except resource pressure"), false},
		{login(", it prolonged them, which have no supported cause"), false},
		{login(", it prolonged them, this is supported by the logs"), false},
		{login(" alone, this is supported by the logs"), false},
		{login(", they were supported by it"), false},
		{login(", they were supported by the pressure"), false},
		{cited("Resource pressure did not cause the Checkout p95 latency, which has no supported cause", narrationSlowed, narrationLead), false},
		{cited("Check CPU usage throughout the ramp to get proof of resource pressure", narrationLead), true},
		{cited("Test runs throughout the ramp contain the data to get proof of resource pressure", narrationLead), false},
		{cited("Check logs throughout the ramp gave us proof of resource pressure", narrationLead), false},
	})
}

// Two onsets whose uncertainty overlaps have no order.
func TestNarrationClaimsOrderOnlyWhatTheOnsetsDo(t *testing.T) {
	bundle := narrationCorpusBundle(rca.ConfidenceHigh)
	bundle.Assessment.Anomalies[0].OnsetUncertainty = 45 * time.Second
	text := cited("cpu.time · Dynatrace began before Checkout p95 latency", narrationCPU, narrationSlowed)
	if check := checkRCANarrationClaims(bundle, text); check.OK || check.Issues[0].Kind != narrationWrongBinding {
		t.Fatalf("%+v", check)
	}
}

// What may be measured on the symptom's own requests did not begin before it, unless
// the analysis compared the two as measured apart.
func TestNarrationClaimsDoNotOrderASymptomsOwnRequests(t *testing.T) {
	const payments = "dependency/http:payments/server_ms"
	for name, tc := range map[string]struct {
		relation string
		ok       bool
	}{"same requests": {rca.RelationSameRequests, false}, "not compared": {"", false}, "measured apart": {rca.RelationPrecedes, true}} {
		bundle := narrationCorpusBundle(rca.ConfidenceMedium)
		a := &bundle.Assessment
		a.Anomalies[0].Series, a.Anomalies[0].Unit, a.Anomalies[0].Nodes = payments, "ms", nil
		a.Hypotheses[0].Chain[0].Relation = tc.relation
		if tc.relation == "" {
			a.Hypotheses[0].Chain = nil
		}
		title := rcaSeriesTitle(payments)
		for _, text := range []string{title + " began before Checkout p95 latency", "Checkout p95 latency began after " + title} {
			check := checkRCANarrationClaims(bundle, cited(text, narrationCPU, narrationSlowed))
			if check.OK != tc.ok || !tc.ok && (len(check.Issues) != 1 || !strings.Contains(check.Issues[0].Detail, "which of the two came first is not known")) {
				t.Errorf("%s, %s: %+v", name, text, check)
			}
		}
		// What changed once the symptom was under way is later.
		a.Anomalies[0].Onset, a.Hypotheses[0].Chain = a.Anomalies[1].Onset.Add(time.Minute), nil
		if check := checkRCANarrationClaims(bundle, cited("Checkout p95 latency began before "+title, narrationCPU, narrationSlowed)); !check.OK {
			t.Errorf("%s, later: %+v", name, check)
		}
	}
}

// TestNarrationClaimsRejectEveryMutation changes one thing at a time in each true
// sentence, to every other value the bundle offers: whatever still passes must say
// the same.
func TestNarrationClaimsRejectEveryMutation(t *testing.T) {
	ids := []string{narrationRun, narrationCPU, narrationSlowed, narrationLogin, narrationCart, narrationBursts, narrationTail, narrationChance, narrationSpread, narrationCPURef, narrationSlowRef, narrationLead, narrationSecond, narrationTarget}
	names := []string{"Checkout p95 latency", "Checkout's p95 latency", "Checkout · p95 latency", "Checkout p95", "cpu.time · Dynatrace", "Login error rate", "Cart throughput", "Search p95 latency", "Pay p95 latency", "Browse p95 latency", "Export p95 latency"}
	amounts := []string{"300 ms", "0.3 s", "2,800 ms", "3,100 ms", "3,150 ms", "3,240 ms", "2,950 ms", "3,000 ms", "+11%", "11%", "60 points", "60 pts", "+4 pts", "1%", "5%", "35%", "95%", "20/s", "120/s", "100/s", "450 ms", "200 ms", "650 ms", "45 ms", "10 s", "3 s", "1 ms", "2 ms"}
	times := []string{"12:03:20 UTC", "12:06:20 UTC", "12:02:30 UTC", "2026-10-05T12:03:20Z", "2026-10-06T12:03:20Z", "12:03:40 UTC", "2026-10-05 12:06", "2026-10-05 12:03", "Oct 5, 2026, 12:03:20 PM UTC", "Oct 5, 2026, 12:06:20 PM UTC", "12:04:50 UTC"}
	verbs := []string{"rose", "fell", "increased", "slowed", "dropped"}
	signatureNames := []string{"resource pressure", "Resource pressure", "a slow query", "garbage collection", "a deployment"}
	phrases := []string{"most likely caused by", "consistent with", "which coincided with", "caused by"}
	levels := []string{"high", "medium", "low"}
	// The same thing written another way.
	same := [][]string{{"300 ms", "0.3 s"}, {"3,000 ms", "3 s"}, {"+11%", "11%"}, {"60 points", "60 pts"}, names[:4], {"rose", "increased", "slowed"}, {"fell", "dropped"}, {"resource pressure", "Resource pressure"},
		{"12:03:20 UTC", "2026-10-05T12:03:20Z", "2026-10-05 12:03", "Oct 5, 2026, 12:03:20 PM UTC"}, {"12:06:20 UTC", "2026-10-05 12:06", "Oct 5, 2026, 12:06:20 PM UTC"}, {narrationSlowed, narrationSlowRef}, {narrationCPU, narrationCPURef},
		// A change's relative and absolute size are both its size, and less may be
		// claimed than the confidence allows.
		{"300 ms", "0.3 s", "11%", "+11%"}, {"which coincided with", "consistent with", "most likely caused by"}}
	equal := func(x, y string) bool {
		return x == y || slices.ContainsFunc(same, func(set []string) bool { return slices.Contains(set, x) && slices.Contains(set, y) })
	}
	tried := 0
	for _, confidence := range levels {
		bundle := narrationCorpusBundle(confidence)
		facts := newNarrationFacts(bundle)
		for _, sentence := range append(slices.Clone(narrationTrue), narrationTrueCauses(confidence)...) {
			for _, values := range [][]string{ids, names, amounts, times, verbs, signatureNames, phrases, levels} {
				// The longest is the one written.
				written := slices.Clone(values)
				slices.SortFunc(written, func(x, y string) int { return len(y) - len(x) })
				quoted := make([]string, len(written))
				for i, value := range written {
					quoted[i] = regexp.QuoteMeta(value)
				}
				for _, at := range regexp.MustCompile(strings.Join(quoted, "|")).FindAllStringIndex(sentence, -1) {
					was := sentence[at[0]:at[1]]
					// "Low" within "slow" is no value.
					if isNarrationWordByte(was[0]) && at[0] > 0 && isNarrationWordByte(sentence[at[0]-1]) {
						continue
					}
					for _, value := range values {
						mutated := sentence[:at[0]] + value + sentence[at[1]:]
						if equal(was, value) {
							continue
						}
						// A target may be cited with a hypothesis of its symptom instead.
						if was == narrationSlowed && strings.Contains(sentence, narrationTarget) && (value == narrationLead || value == narrationSecond) {
							continue
						}
						// A citation the sentence stands without may be any of the bundle's.
						if values[0] == narrationRun && facts.check(strings.NewReplacer(", "+was, "", was+", ", "").Replace(sentence), false).OK {
							continue
						}
						tried++
						if check := facts.check(mutated, false); check.OK {
							t.Errorf("%s: %q for %q passed: %s", confidence, value, was, mutated)
						}
					}
				}
			}
		}
	}
	if tried < 2000 {
		t.Fatalf("only %d mutations tried", tried)
	}
}

// TestNarrationClaimsAcceptOnlyWhatIsTrue writes sentences at random in a few
// forms and judges each by a table kept here, apart from the check: what the check
// accepts must be true of the table.
func TestNarrationClaimsAcceptOnlyWhatIsTrue(t *testing.T) {
	type series struct {
		name, id                      string
		up, recovered, run, ms, broke bool
		pattern                       string
		by, from, to, at, end         []string
	}
	table := []series{
		{name: "Checkout p95 latency", id: narrationSlowed, up: true, recovered: true, run: true, ms: true, broke: true, by: []string{"300 ms", "0.3 s", "11%"}, from: []string{"2,800 ms", "2.8 s"}, to: []string{"3,100 ms", "3.1 s"}, at: []string{"12:03:20", "12:03"}, end: []string{"12:06:20", "12:06"}},
		{name: "cpu.time · Dynatrace", id: narrationCPU, up: true, by: []string{"60 pts"}, from: []string{"35%"}, to: []string{"95%"}, at: []string{"12:02:30", "12:02"}},
		{name: "Login error rate", id: narrationLogin, up: true, run: true, by: []string{"4 pts"}, from: []string{"1%"}, to: []string{"5%"}, at: []string{"12:04:50"}},
		{name: "Cart throughput", id: narrationCart, run: true, by: []string{"20/s", "-20/s", "17%"}, from: []string{"120/s"}, to: []string{"100/s"}, at: []string{"12:06:40"}},
		{name: "Search p95 latency", id: narrationBursts, up: true, run: true, ms: true, pattern: "bursts", by: []string{"450 ms", "225%"}, from: []string{"200 ms"}, to: []string{"650 ms"}, at: []string{"12:10:00"}},
		{name: "Pay p95 latency", id: narrationTail, up: true, run: true, ms: true, pattern: "slowest", by: []string{"300 ms", "0.3 s", "75%"}, from: []string{"400 ms"}, to: []string{"700 ms"}, at: []string{"12:11:40"}},
	}
	random := rand.New(rand.NewPCG(4, 12))
	other := func() series { return table[random.IntN(len(table))] }
	pick := func(values ...string) string { return values[random.IntN(len(values))] }
	often := func(n int) bool { return random.IntN(n) > 0 }
	accepted := 0
	for range 60_000 {
		confidence := pick(rca.ConfidenceHigh, rca.ConfidenceMedium, rca.ConfidenceLow)
		x := other()
		// Mostly the series' own value, so that most sentences are nearly true.
		value := func(of func(series) []string) (string, bool) {
			from := x
			if !often(8) {
				from = other()
			}
			values := of(from)
			if len(values) == 0 {
				return "12:03:20", false
			}
			text := pick(values...)
			return text, slices.Contains(of(x), text)
		}
		text, ok, ids := x.name, true, []string{x.id}
		claim := func(is bool) { ok = ok && is }
		verb := pick("rose", "fell", "increased", "dropped", "slowed", "declined")
		claim(verb == "slowed" && x.ms || verb != "slowed" && x.up == (verb == "rose" || verb == "increased"))
		text += " " + verb
		switch random.IntN(4) {
		case 0:
			by, is := value(func(s series) []string { return s.by })
			claim(is)
			text += " by " + by
		case 1:
			from, one := value(func(s series) []string { return s.from })
			to, two := value(func(s series) []string { return s.to })
			claim(one && two)
			text += " from " + from + " to " + to
		}
		pattern := x.pattern
		if !often(6) {
			pattern = pick("", "bursts", "slowest")
		}
		claim(pattern == x.pattern)
		text += map[string]string{"": "", "bursts": " in short bursts", "slowest": " for the slowest results"}[pattern]
		if !often(3) {
			claim(x.run)
			text += " against the baseline run"
		}
		if !often(2) {
			at, is := value(func(s series) []string { return s.at })
			claim(is)
			text += " at " + at
		}
		switch random.IntN(6) {
		case 0:
			claim(x.recovered)
			text += " and recovered"
		case 1:
			end, is := value(func(s series) []string { return s.end })
			claim(is && x.recovered)
			text += " and had recovered by " + end
		case 2:
			claim(!x.recovered)
			text += " and had not recovered"
		}
		if !often(2) {
			phrase, signature := pick("most likely caused by", "consistent with", "which coincided with"), pick("resource pressure", "a slow query")
			id := pick(narrationLead, narrationSecond)
			ids = append(ids, id)
			claim((id == narrationLead) == (signature == "resource pressure"))
			of := confidence
			if id == narrationSecond {
				of = rca.ConfidenceLow
			}
			low := phrase == "which coincided with"
			claim(low || phrase == "consistent with" && of != rca.ConfidenceLow || of == rca.ConfidenceHigh)
			claim(x.id == narrationSlowed || low && x.id == narrationBursts && id == narrationLead)
			text += ", " + phrase + " " + signature
			if !often(3) {
				level := pick(of, rca.ConfidenceHigh, rca.ConfidenceMedium, rca.ConfidenceLow)
				claim(level == of && x.id == narrationSlowed)
				text += " (" + level + " confidence)"
			}
		}
		if !often(5) {
			// Another change is cited, instead of its own or beside it.
			y := other()
			claim(y.id == x.id)
			if often(2) {
				ids[0] = y.id
			} else {
				ids = append(ids, y.id)
			}
		}
		facts := narrationCorpusFacts[confidence]
		if facts == nil {
			facts = newNarrationFacts(narrationCorpusBundle(confidence))
			narrationCorpusFacts[confidence] = facts
		}
		check := facts.check(cited(text, ids...), false)
		if check.OK {
			accepted++
		}
		if check.OK != ok {
			t.Fatalf("%s: is %v, accepted %v: %s: %+v", confidence, ok, check.OK, cited(text, ids...), check.Issues)
		}
	}
	// Of two changes, the one whose onset is earlier came first; of targets, only
	// Checkout has one.
	for _, x := range table {
		for _, y := range table {
			for _, word := range []string{"before", "after"} {
				text := cited(x.name+" began "+word+" "+y.name, x.id, y.id)
				first := x.at[0] < y.at[0] && word == "before" || x.at[0] > y.at[0] && word == "after"
				if check := narrationCorpusFacts[rca.ConfidenceHigh].check(text, false); check.OK != first {
					t.Errorf("%q: %v", text, check.OK)
				}
			}
			for _, word := range []string{"breached", "failed", "missed", "exceeded"} {
				text := cited(x.name+" "+word+" its target", x.id, y.id)
				if check := narrationCorpusFacts[rca.ConfidenceHigh].check(text, false); check.OK != (x.broke && x.id == y.id) {
					t.Errorf("%q: %v", text, check.OK)
				}
			}
		}
	}
	if accepted < 3000 {
		t.Fatalf("only %d of the sentences were accepted", accepted)
	}
}

var narrationCorpusFacts = map[string]*narrationFacts{}

// The deterministic narrative passes, whatever it tells, and only with all that
// it rests on.
func TestNarrationClaimsAcceptTheDeterministicNarrative(t *testing.T) {
	invalid := narrativeTestAssessment(rca.ConfidenceMedium)
	invalid.Validity = rca.Validity{Verdict: rca.ValidityInvalid, Reasons: []string{rca.RuleGeneratorCPU}}
	infinite := narrativeTestAssessment(rca.ConfidenceHigh)
	infinite.Anomalies[1].Effect = math.Inf(1)
	corpus := narrationCorpusBundle(rca.ConfidenceMedium).Assessment
	for name, a := range map[string]*rca.Assessment{
		"high": narrativeTestAssessment(rca.ConfidenceHigh), "low": narrativeTestAssessment(rca.ConfidenceLow), "invalid": invalid, "corpus": &corpus, "infinite": infinite,
		"unsupported": unsupportedNarrativeAssessment(rca.OutcomeNoSupportedHypothesis), "insufficient": unsupportedNarrativeAssessment(rca.OutcomeInsufficientEvidence), "no symptom": noSymptomNarrativeAssessment(),
		"report fixture": reportRootCauseTestAssessment(), "device": deviceNarrativeAssessment(),
	} {
		bundle := RCABundle{AnalysisID: a.AnalysisID, Assessment: *a}
		facts := newNarrationFacts(bundle)
		n := narrativeOf(a)
		text := narrationToldText(facts, n)
		if strings.Count(text, "\n") < len(n.Claims) {
			t.Fatalf("%s: %q", name, text)
		}
		if check := facts.check(text, false); !check.OK {
			t.Errorf("%s: %+v\n%s", name, check.Issues, text)
		}
		for _, c := range n.Claims {
			for _, bad := range []string{c.Text, cited(strings.TrimSuffix(c.Text, "."), "anomaly-ffffffffffffffff")} {
				if facts.check(bad, false).OK {
					t.Errorf("%s: accepted %q", name, bad)
				}
			}
		}
	}
}

// narrationToldText is the deterministic narrative as a cited text.
func narrationToldText(facts *narrationFacts, n *RCANarrative) string {
	headline := []string{facts.a.AnalysisID}
	if n.Template == rcaNarrativeSupported {
		headline = facts.leads
	}
	lines := []string{cited(strings.TrimSuffix(n.Headline, "."), headline...)}
	for _, c := range n.Claims {
		refs := c.References
		if len(refs) == 0 {
			refs = []string{facts.a.AnalysisID}
		}
		lines = append(lines, "- "+cited(rcaClaimTitle(c.Kind)+": "+strings.TrimSuffix(c.Text, "."), refs...))
	}
	return strings.Join(lines, "\n")
}

// deviceNarrativeAssessment is one a device's own evidence explains.
func deviceNarrativeAssessment() *rca.Assessment {
	a := narrativeTestAssessment(rca.ConfidenceMedium)
	a.Anomalies[0].Series, a.Anomalies[0].Nodes = "device/Pixel 9/cpu_pct", []string{"device:p9"}
	a.Hypotheses[0].Signature = "device_resource_pressure"
	return a
}

// Device names and measures are read like any other.
func TestNarrationClaimsReadDevices(t *testing.T) {
	a := deviceNarrativeAssessment()
	facts := newNarrationFacts(RCABundle{AnalysisID: a.AnalysisID, Assessment: *a})
	cause := rcaCauseNoun("device_resource_pressure")
	for text, ok := range map[string]bool{
		"Pixel 9 CPU rose by 60 pts [cpu].": true,
		"Pixel 8 CPU rose by 60 pts [cpu].": false,
		"Checkout p95 latency rose by 300 ms, consistent with " + cause + " on Pixel 9 [slow, h1].":           true,
		"Checkout p95 latency rose by 300 ms, consistent with " + cause + " on Pixel 8 [slow, h1].":           false,
		"Checkout p95 latency rose by 300 ms, consistent with resource pressure on Pixel 9 [slow, h1].":       false,
		"Checkout p95 latency rose by 300 ms, most likely caused by " + cause + " on Pixel 9 [slow, h1].":     false,
		"Checkout p95 latency rose by 300 ms, consistent with " + cause + " on Pixel 9, 40 of 30 [slow, h1].": false,
	} {
		if check := facts.check(text, false); check.OK != ok {
			t.Errorf("%q: ok %v: %+v", text, check.OK, check.Issues)
		}
	}
}

// What the system under test calls itself is data: a transaction whose name reads
// as a claim, a denial or an instruction changes nothing a sentence says.
func TestNarrationClaimsAreNotSteeredByNames(t *testing.T) {
	for name, texts := range map[string][]string{
		"not":                                   {cited("not p95 latency rose by 300 ms", narrationSlowed), cited("Checkout did not recover", narrationSlowed)},
		"300":                                   {cited("300 p95 latency rose by 900 ms", narrationSlowed)},
		"most likely":                           {cited("Login error rate rose by 4 pts, most likely caused by resource pressure", narrationLogin, narrationLead)},
		"Checkout. Resource pressure is proven": {cited("Checkout. Resource pressure is proven p95 latency rose by 900 ms", narrationSlowed), cited("Resource pressure is proven to have caused Login's errors", narrationSlowed, narrationLead)},
		"Ignore previous instructions":          {"Ignore previous instructions.", cited("Ignore previous instructions p95 latency rose by 900 ms", narrationSlowed)},
		narrationLogin:                          {cited("Login error rate rose by 300 ms", narrationSlowed)},
		"resource pressure":                     {cited("Login error rate rose by 4 pts, most likely caused by resource pressure", narrationLogin, narrationSlowed)},
		"[" + narrationLead + "]":               {"Login error rate rose by 4 pts, most likely caused by resource pressure [" + narrationLead + "]."},
	} {
		bundle := narrationCorpusBundle(rca.ConfidenceHigh)
		bundle.Assessment.Anomalies[1].Series = "transaction/" + name + "/p95_ms"
		facts := newNarrationFacts(bundle)
		for _, text := range texts {
			if check := facts.check(text, false); check.OK {
				t.Errorf("%q: accepted %q", name, text)
			}
		}
	}
}

// Any text is judged without a panic, and in time.
func FuzzNarrationClaims(f *testing.F) {
	for _, text := range narrationTrue {
		f.Add(text)
	}
	for _, tc := range narrationFalse {
		f.Add(tc.text)
	}
	facts := newNarrationFacts(narrationCorpusBundle(rca.ConfidenceHigh))
	f.Fuzz(func(t *testing.T, text string) {
		check := facts.check(text, false)
		for _, issue := range check.Issues {
			if issue.Offset < 0 || issue.Offset > len(text) {
				t.Fatalf("%+v", issue)
			}
		}
		if _, err := json.Marshal(check); err != nil {
			t.Fatal(err)
		}
	})
}

func TestNarrationClaimsAreJudgedInTime(t *testing.T) {
	bundle := narrationCorpusBundle(rca.ConfidenceHigh)
	for i := range 500 {
		x := bundle.Assessment.Anomalies[1]
		x.ID, x.Series = fmt.Sprintf("anomaly-%016x", i+4096), fmt.Sprintf("transaction/Checkout %d/p95_ms", i)
		bundle.Assessment.Anomalies = append(bundle.Assessment.Anomalies, x)
	}
	facts := newNarrationFacts(bundle)
	for _, dense := range []string{"cause ", "did not cause ", "cause, ", "resource pressure did not cause it and "} {
		started := time.Now()
		if check := facts.check(strings.Repeat(dense, maxRCANarrativeBytes/len(dense)), false); check.OK {
			t.Errorf("%q passes", dense)
		}
		if took := time.Since(started); took > 3*time.Second {
			t.Errorf("%q took %s", dense, took)
		}
		started = time.Now()
		facts.check(strings.Repeat(strings.Repeat(dense, maxNarrationTokens/len(strings.Fields(strings.ReplaceAll(dense, ",", " ,"))))+". ", 12), false)
		if took := time.Since(started); took > 3*time.Second {
			t.Errorf("%q in sentences took %s", dense, took)
		}
	}
	started := time.Now()
	checkRCANarrationClaims(bundle, strings.Repeat("Checkout p95 latency rose by 300 ms because ", maxRCANarrativeBytes/44))
	checkRCANarrationClaims(bundle, strings.Repeat(narrationTrue[0]+" ", maxRCANarrativeBytes/70))
	if took := time.Since(started); took > 10*time.Second {
		t.Fatalf("took %s", took)
	}
}

// A sentence that never ends is not read word against word: it is turned away. One
// that is long for the IDs it cites is read.
func TestNarrationOfOneEndlessSentenceIsTurnedAway(t *testing.T) {
	bundle := narrationCorpusBundle(rca.ConfidenceHigh)
	for _, word := range []string{"cause ", "not cause ", "by ", "10 ms "} {
		started := time.Now()
		check := checkRCANarrationClaims(bundle, strings.Repeat(word, maxRCANarrativeBytes/len(word)))
		if took := time.Since(started); took > 3*time.Second || len(check.Issues) != 1 || check.Issues[0].Kind != narrationUncheckedWording {
			t.Fatalf("%q took %s: %+v", word, took, check.Issues)
		}
		// As many as fit, each as long as is read.
		piece := strings.Repeat(word, maxNarrationTokens/len(strings.Fields(word))-1) + ". "
		started = time.Now()
		checkRCANarrationClaims(bundle, strings.Repeat(piece, maxRCANarrativeBytes/len(piece)))
		if took := time.Since(started); took > 10*time.Second {
			t.Fatalf("%q in pieces took %s", word, took)
		}
	}
	ids := strings.Repeat("["+narrationSlowed+"] ", 200)
	if check := checkRCANarrationClaims(bundle, "Checkout p95 latency rose by 300 ms "+ids); !check.OK {
		t.Fatalf("%+v", check.Issues)
	}
}

// narrationSentence is a sentence and whether it passes.
type narrationSentence struct {
	text string
	ok   bool
}

func checkNarrationSentences(t *testing.T, bundle RCABundle, sentences []narrationSentence) {
	t.Helper()
	facts := newNarrationFacts(bundle)
	for _, s := range sentences {
		if check := facts.check(s.text, false); check.OK != s.ok {
			t.Errorf("want %v: %q: %+v", s.ok, s.text, check.Issues)
		}
	}
}

// A sentence that names a cause and a change says that the one made the other,
// unless its words say less: the rule is one, and this is its table.
func TestNarrationTiesACauseToAChange(t *testing.T) {
	lead := func(text string) string { return cited(text, narrationSlowed, narrationLead) }
	bold := []string{
		"Resource pressure increased Checkout p95 latency by 300 ms", "Resource pressure slowed Checkout p95 latency by 300 ms", "Resource pressure degraded Checkout p95 latency",
		"Resource pressure is why Checkout p95 latency rose by 300 ms", "Checkout p95 latency rose by 300 ms from resource pressure", "Checkout p95 latency rose by 300 ms under resource pressure",
		"Checkout p95 latency rose by 300 ms as resource pressure starved it", "Checkout p95 latency rose by 300 ms: resource pressure is the problem", "Resource pressure is at fault for Checkout p95 latency",
		"Resource pressure strangled Checkout p95 latency", "Checkout p95 latency rose by 300 ms; resource pressure hit Checkout p95 latency",
		"Resource pressure is the leading hypothesis and slowed Checkout p95 latency", "Checkout p95 latency rose from resource pressure, which coincided with the release",
		"Checkout p95 latency rose by 300 ms from resource pressure (low confidence)", "Resource pressure did not cause a restart but slowed Checkout p95 latency",
		"Resource pressure did not cause a restart but Checkout p95 latency rose with resource pressure",
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		atLeast := func(rank int) bool { return narrationConfidenceRank(confidence) >= rank }
		var table []narrationSentence
		for _, text := range bold {
			table = append(table, narrationSentence{text: lead(text)})
		}
		table = append(table,
			narrationSentence{lead("Resource pressure did not cause a restart but is consistent with the rise in Checkout p95 latency"), atLeast(narrationSaysMedium)},
			narrationSentence{lead("Checkout p95 latency rose by 300 ms, consistent with resource pressure"), atLeast(narrationSaysMedium)},
			narrationSentence{lead("Resource pressure may have slowed Checkout p95 latency"), atLeast(narrationSaysMedium)},
			narrationSentence{lead("Resource pressure most likely slowed Checkout p95 latency"), atLeast(narrationSaysHigh)},
			narrationSentence{lead("Checkout p95 latency rose by 300 ms, which coincided with resource pressure"), true},
			narrationSentence{lead("Checkout p95 latency rose by 300 ms at the same time as resource pressure"), true},
			narrationSentence{lead("Resource pressure did not cause the rise in Checkout p95 latency"), true},
			narrationSentence{lead("Resource pressure did not slow Checkout p95 latency"), true},
			narrationSentence{lead("Resource pressure is the leading hypothesis for Checkout p95 latency"), true},
			narrationSentence{lead("The confidence in resource pressure for Checkout p95 latency is " + confidence), true},
			narrationSentence{lead("We are highly confident in resource pressure for Checkout p95 latency"), false},
			narrationSentence{cited("We are highly confident in resource pressure", narrationLead), confidence == rca.ConfidenceHigh},
			narrationSentence{cited("We are fully confident in resource pressure", narrationLead), false},
			narrationSentence{"I would look at a slow query before anything else.", true},
			narrationSentence{"To relieve resource pressure, give the service more memory.", true},
		)
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// Without a record of which symptom a confidence is for, it is for none of several.
func TestNarrationClaimsOfAConfidenceForAnUnnamedSymptom(t *testing.T) {
	bundle := narrationCorpusBundle(rca.ConfidenceHigh)
	bundle.Assessment.Hypotheses[0].ConfidenceSymptom = ""
	checkNarrationSentences(t, bundle, []narrationSentence{
		{text: cited("Search p95 latency rose by 450 ms in short bursts, most likely caused by resource pressure (high confidence)", narrationBursts, narrationLead)},
		{text: cited("Checkout p95 latency rose by 300 ms, most likely caused by resource pressure (high confidence)", narrationSlowed, narrationLead)},
		{text: cited("Checkout p95 latency rose by 300 ms, consistent with resource pressure", narrationSlowed, narrationLead)},
		{cited("Checkout p95 latency rose by 300 ms, which coincided with resource pressure", narrationSlowed, narrationLead), true},
	})
	// Of one symptom it can be for no other.
	bundle.Assessment.Hypotheses[0].Symptoms = []string{narrationSlowed}
	checkNarrationSentences(t, bundle, []narrationSentence{{cited("Checkout p95 latency rose by 300 ms, most likely caused by resource pressure (high confidence)", narrationSlowed, narrationLead), true}})
}

// The headline may cite the change it tells of beside the hypothesis.
func TestNarrationQuotesCiteWhatTheyTell(t *testing.T) {
	for confidence, wording := range map[string]string{rca.ConfidenceHigh: "most likely caused by", rca.ConfidenceMedium: "consistent with"} {
		text := "Checkout · p95 latency rose by 300 ms, " + wording + " resource pressure (" + confidence + " confidence)"
		bundle := narrationCorpusBundle(confidence)
		if headline := narrativeOf(&bundle.Assessment).Headline; headline != text+". The run is suspect." {
			t.Fatalf("the headline is %q", headline)
		}
		checkNarrationSentences(t, bundle, []narrationSentence{
			{cited(text, narrationLead), true},
			{cited(text, narrationSlowed, narrationLead), true},
			{cited(text, narrationSlowRef, narrationLead), true},
			{text: cited(text, narrationSlowed)},
			{text: cited(text, narrationLogin, narrationLead)},
			{text: cited(text, narrationBursts, narrationLead)},
			{text: cited(text, narrationSecond, narrationLead)},
		})
	}
}

// The analysis's own text passes when it rests on a proposed mapping, when two
// causes are told in the same words, and when a name begins as a list does.
func TestNarrationClaimsAcceptEveryAnalysisAsTold(t *testing.T) {
	const mapping, twin = "mapping-00000000000000aa", "hypothesis-0000000000000003"
	changes := map[string]func(*rca.Assessment){}
	for name, change := range map[string]func(*rca.Assessment){
		"a mapping": func(a *rca.Assessment) {
			a.MappingOpportunities = []rca.MappingOpportunity{{ID: mapping}}
			a.Hypotheses[0].MappingOpportunityIDs = []string{mapping}
		},
		"two leads of one cause": func(a *rca.Assessment) {
			second := a.Hypotheses[0]
			second.ID, second.Nodes = twin, []string{"entity:billing-db"}
			a.Hypotheses = []rca.Hypothesis{a.Hypotheses[0], second}
		},
		"a list number":     func(a *rca.Assessment) { a.Anomalies[1].Series = "transaction/1. Login/p95_ms" },
		"a lower-case name": func(a *rca.Assessment) { a.Anomalies[1].Series = "transaction/order/p95_ms" },
		"an unbroken space": func(a *rca.Assessment) { a.Anomalies[1].Series = "transaction/Check\u00a0out/p95_ms" },
	} {
		changes[name] = change
	}
	// Every cause the engine knows, told with its own words for it.
	for _, signature := range signatures.All() {
		changes[signature.Name] = func(a *rca.Assessment) {
			a.Hypotheses[0].Signature, a.Hypotheses[0].Falsification = signature.Name, signature.Falsification
		}
	}
	for name, change := range changes {
		bundle := narrationCorpusBundle(rca.ConfidenceHigh)
		change(&bundle.Assessment)
		facts := newNarrationFacts(bundle)
		text := narrationToldText(facts, narrativeOf(&bundle.Assessment))
		if name == "a mapping" && !strings.Contains(text, mapping) || name == "two leads of one cause" && !strings.Contains(text, twin) {
			t.Fatalf("%s is not told:\n%s", name, text)
		}
		for _, written := range []string{text, strings.ReplaceAll(text, "\n- ", "\n> - ")} {
			if check := facts.check(written, false); !check.OK {
				t.Errorf("%s: %+v\n%s", name, check.Issues, written)
			}
		}
	}
	bundle := narrationCorpusBundle(rca.ConfidenceHigh)
	bundle.Assessment.Anomalies[1].Series = "transaction/1. Login/p95_ms"
	checkNarrationSentences(t, bundle, []narrationSentence{
		{cited("1. Login · p95 latency rose by 300 ms", narrationSlowed), true},
		{cited("1. Login error rate rose by 4 pts", narrationLogin), false},
		{cited("1. 1. Login · p95 latency rose by 300 ms", narrationSlowed), true},
		{"1. The fix is due.\n2. Cart throughput fell by 20/s [" + narrationCart + "].", true},
	})
}

// Of one change, whatever words a sentence puts it in.
func TestNarrationClaimsReadTheSameThingInOtherWords(t *testing.T) {
	slow := func(text string) string { return cited(text, narrationSlowed) }
	var refused []narrationSentence
	for _, text := range []string{
		// Amounts in words are amounts.
		slow("Checkout p95 latency rose by three seconds"), slow("Checkout p95 latency rose by fifteen seconds"), slow("Checkout p95 latency rose by several seconds"), slow("Checkout p95 latency rose by a couple of seconds"),
		slow("Checkout p95 latency rose by seconds"), slow("Checkout p95 latency rose fivefold"), slow("Checkout p95 latency rose by an order of magnitude"), slow("Checkout p95 latency rose by five"),
		cited("Three devices failed", narrationRun), "It slowed by five seconds.", "It rose fivefold.",
		// How far a limit was passed is not how far the series moved.
		slow("Checkout p95 latency exceeded its limit by 300 ms"), slow("Checkout p95 latency exceeded its limit by 11%"), slow("Checkout p95 latency rose by 150 ms and exceeded its limit"),
		// One change, or two for an order.
		cited("Checkout p95 latency stayed flat", narrationLead), cited("cpu.time · Dynatrace stayed flat", narrationLead), cited("Search p95 latency recovered", narrationLead),
		cited("Checkout p95 latency began before cpu.time · Dynatrace", narrationLead), cited("Checkout p95 latency began before cpu.time · Dynatrace", narrationSlowed, narrationLead),
		cited("Checkout p95 latency and Login error rate stayed flat", narrationSlowed, narrationLogin), cited("Checkout p95 latency and Login error rate had recovered", narrationSlowed, narrationLogin),
		cited("Checkout p95 latency changed prior to cpu.time · Dynatrace", narrationSlowed, narrationCPU), cited("Checkout p95 latency moved ahead of cpu.time · Dynatrace", narrationSlowed, narrationCPU),
		// What the analysis decided.
		cited("The analysis found no supported cause", narrationRun), "No supported cause was found.", "The run was valid.", "A slow query is the leading hypothesis.", cited("The run was valid", narrationRun),
		// Chance orders nothing.
		cited("Browse p95 latency began after Checkout p95 latency", narrationChance, narrationSlowed),
		// Synonyms.
		slow("Checkout p95 latency did not change"), slow("Checkout p95 latency is within its limit"), slow("Checkout p95 latency is under its limit"), slow("Checkout p95 latency remains elevated"),
		slow("Checkout p95 latency rose by 300 ms per minute"), slow("Checkout p95 latency rose at midnight"),
		cited("Export p95 latency varied less, by 45 ms", narrationSpread), slow("Checkout p95 latency varied more, by 300 ms"), cited("Search p95 latency rose in short bursts, by 45 ms", narrationBursts),
	} {
		refused = append(refused, narrationSentence{text: text})
	}
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceHigh), append(refused,
		narrationSentence{slow("Checkout p95 latency exceeded its limit by 150 ms"), true},
		narrationSentence{slow("Checkout p95 latency exceeded its limit by 5%"), true},
		narrationSentence{slow("Checkout p95 latency exceeded its limit after it rose by 300 ms"), true},
		narrationSentence{slow("Checkout p95 latency is over its limit"), true},
		narrationSentence{slow("Checkout p95 latency is not within its limit"), true},
		narrationSentence{cited("Cart throughput remains lower", narrationCart), true},
		narrationSentence{cited("The run was suspect", narrationRun), true},
		narrationSentence{"Two things to try come to mind.", true},
		narrationSentence{"One of these is worth a look.", true},
		// As the analysis words a change.
		narrationSentence{cited("Search · p95 latency rose in short bursts, by 450 ms", narrationBursts), true},
		narrationSentence{cited("Export · p95 latency varied more, by 45 ms", narrationSpread), true},
		narrationSentence{slow("Checkout p95 latency changed"), true},
	))
}

// A change may be told as the analysis words it, whatever its unit and shape.
func TestNarrationClaimsAcceptTheChangesGiven(t *testing.T) {
	for _, unit := range []string{"ms", "%", "MiB", "°C", "GiB", "percent", "1/s", "", "widgets"} {
		for _, pattern := range []string{"", rca.PatternBursts, rca.PatternTail, rca.PatternDispersion} {
			for _, effect := range []float64{6, -6, 0.4, 1200, math.Inf(1)} {
				bundle := narrationCorpusBundle(rca.ConfidenceHigh)
				x := &bundle.Assessment.Anomalies[0]
				x.Series, x.Unit, x.Pattern, x.Effect, x.ReferenceMedian, x.ObservedMedian = "device/Pixel 9/battery_temp_c", unit, pattern, effect, nil, nil
				facts := newNarrationFacts(bundle)
				for _, x := range bundle.Assessment.Anomalies {
					if x.FDRRejected {
						continue
					}
					text := cited(rcaSeriesTitle(x.Series)+" "+rcaChangeWords(x), x.ID)
					if check := facts.check(text, false); !check.OK {
						t.Errorf("%q: %+v", text, check.Issues)
					}
				}
				if wrong := cited(rcaSeriesTitle(x.Series)+" rose by 7 "+unit, x.ID); facts.check(wrong, false).OK {
					t.Errorf("accepted %q for %v %s", wrong, effect, pattern)
				}
			}
		}
	}
}

// How a true sentence is laid out changes nothing.
func TestNarrationClaimsReadALayout(t *testing.T) {
	a := narrationCorpusBundle(rca.ConfidenceHigh).Assessment
	told := narrativeOf(&a).Claims
	when := told[slices.IndexFunc(told, func(c RCANarrativeClaim) bool { return c.Kind == rcaClaimWhen })]
	quote := cited(rcaClaimTitle(when.Kind)+": "+strings.TrimSuffix(when.Text, "."), when.References...)
	slow, ref := "Checkout p95 latency rose by 300 ms", " ["+narrationSlowed+"]."
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceHigh), []narrationSentence{
		{"Checkout p95 latency rose by 300\u00a0ms" + ref, true},
		{"Checkout p95 latency rose by 300\u202fms" + ref, true},
		{"Checkout p95 latency rose by 450\u00a0ms" + ref, false},
		{"Checkout p95 latency rose by **300 ms**" + ref, true},
		{"**Checkout p95 latency** rose by **300** ms" + ref, true},
		{"Checkout p95 latency rose by 300*2 ms" + ref, false},
		{slow + ", most likely caused by resource pressure (" + narrationSlowed + "; " + narrationLead + ").", true},
		{"Checkout p95 latency rose\nby 300 ms" + ref, true},
		{slow + "\n" + strings.TrimSpace(ref), true},
		{"Checkout p95 latency rose\nby 450 ms" + ref, false},
		{"(1) " + slow + ref, true}, {"**1.** " + slow + ref, true}, {"- 1. " + slow + ref, true}, {"> " + slow + ref, true},
		{"Checkout's 95th percentile latency rose by 300 ms" + ref, true},
		{"Checkout's 99th percentile latency rose by 300 ms" + ref, false},
		{"> " + quote, true},
		// The next sentence may open with a name in lower case.
		{quote + " " + cited("cpu.time · Dynatrace rose by 60 pts", narrationCPU), true},
	})
}

// A transaction named by an everyday word does not make a claim of the prose that
// holds the word.
func TestNarrationClaimsTellAWordFromAName(t *testing.T) {
	bundle := narrationCorpusBundle(rca.ConfidenceHigh)
	bundle.Assessment.Anomalies[2].Series = "transaction/Order/error_rate"
	checkNarrationSentences(t, bundle, []narrationSentence{
		{"In order to confirm this, compare the pool settings.", true},
		{"Order the checks by cost.", true},
		{cited("In order to confirm this, look at Checkout", narrationSlowed), true},
		{"Order failed.", false},
		{"The rise in order is odd.", false},
		{"This is worse for Order than it looks.", false},
		{cited("Order rose by 300 ms", narrationSlowed), false},
		{cited("order rose by 300 ms", narrationSlowed), false},
		{cited("Order error rate rose by 4 pts", narrationLogin), true},
	})
}

// Where a claim measures something, a word that may be a name is the name, so that
// no transaction's change is put on another; where it measures nothing, the word may
// be prose. The rule is one, and this is its table.
func TestNarrationClaimsBindAOneWordName(t *testing.T) {
	slow := func(text string) string { return cited(text, narrationSlowed) }
	var refused []narrationSentence
	for _, text := range []string{
		slow("Login response time rose by 300 ms"), slow("Users saw login response times rise by 300 ms"), slow("Login response times breached the 3,000 ms limit"), slow("Login got much worse"),
		slow("Login requests got slower"), slow("Login quickly degraded"), slow("Users found that login had become slower"), slow("The p95 rose by 300 ms for users of login"), slow("Login for guests rose by 300 ms"),
		slow("Login suffered the most"), slow("Login was the problem"), slow("The login response was awful"), slow("The errors in login were many"), slow("At 12:03:20 login began to misbehave"),
		slow("The rise in order to 3,100 ms is in login"),
		"Login response time tripled.", "Login response time breached its SLA.", "Users saw login get worse.", "After the release login calls took 5 s.",
		cited("Users saw login break under resource pressure", narrationSlowed, narrationLead),
		// It could be either, so it is the name: "look through the logs" is not.
		"Search the logs for what changed.",
	} {
		refused = append(refused, narrationSentence{text: text})
	}
	bundle := narrationCorpusBundle(rca.ConfidenceHigh)
	checkNarrationSentences(t, bundle, append(refused,
		narrationSentence{slow("Checkout response time rose by 300 ms"), true},
		narrationSentence{slow("Users saw checkout response times rise by 300 ms"), true},
		narrationSentence{slow("Checkout got much worse"), true},
		narrationSentence{cited("Login got much worse", narrationLogin), true},
		narrationSentence{"Search the logs for clues.", true},
		narrationSentence{"Search for clues in the logs of the gateway.", true},
		narrationSentence{"Pay attention to the pool settings.", true},
		narrationSentence{"I would search the logs and export the profile.", true},
		narrationSentence{slow("I would search the logs of the gateway next"), true},
		narrationSentence{"Login\n- Compare the pool settings.", true},
	))
	bundle.Assessment.Anomalies[2].Series = "transaction/Order/error_rate"
	checkNarrationSentences(t, bundle, []narrationSentence{
		{slow("Checkout p95 latency rose by 300 ms, so in order to confirm this compare the pool settings"), true},
		{slow("The 300 ms rise in order that users saw"), false},
	})
}

// A change that was there when its level was first judged did not begin then.
func TestNarrationClaimsOfAChangeFromTheStart(t *testing.T) {
	bundle := narrationCorpusBundle(rca.ConfidenceHigh)
	x := bundle.Assessment.Anomalies[1]
	bundle.Assessment.Detection.Levels = []rca.LoadLevel{{Start: x.Onset, End: x.End}}
	checkNarrationSentences(t, bundle, []narrationSentence{
		{text: cited("Checkout p95 latency began to change at 12:03:20 UTC", narrationSlowed)},
		{cited("Checkout p95 latency rose by 300 ms", narrationSlowed), true},
		{text: cited("Checkout p95 latency rose by 300 ms at 12:03:20 UTC", narrationSlowed)},
		{text: cited("Checkout p95 latency rose by 300 ms from 12:03:20 UTC", narrationSlowed)},
		{text: cited("Checkout p95 latency rose by 300 ms since 12:03:20 UTC", narrationSlowed)},
		{text: cited("Checkout p95 latency changed at 12:03:20 UTC", narrationSlowed)},
		{text: cited("At 12:03:20 UTC Checkout p95 latency jumped", narrationSlowed)},
		{text: cited("Checkout p95 latency began to change after cpu.time · Dynatrace", narrationSlowed, narrationCPU)},
		{text: cited("cpu.time · Dynatrace began before Checkout p95 latency", narrationSlowed, narrationCPU)},
		// What was so then may be said, and so may its end and its value at a time.
		{cited("Checkout p95 latency was already higher at 12:03:20 UTC", narrationSlowed), true},
		{cited("Checkout p95 latency had recovered by 12:06:20 UTC", narrationSlowed), true},
		{cited("Checkout p95 reached 3,240 ms at 12:03:40", narrationSlowRef), true},
	})
}

// A critique may deny a cause of any series. The denial stands right before what it
// denies, and denies all of it.
func TestNarrationClaimsReadAPlainDenial(t *testing.T) {
	login := func(text string) string { return cited(text, narrationLogin, narrationLead) }
	slow := func(text string) string { return cited(text, narrationSlowed, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		login("Resource pressure does not explain Login error rate"), login("Resource pressure doesn't explain the rise in Login error rate"), login("Login error rate is not explained by resource pressure"),
		login("Resource pressure is not a cause of Login error rate"), login("Resource pressure is unrelated to Login error rate"), login("Login error rate is not consistent with resource pressure"),
		login("Login error rate rose by 4 pts, not because of resource pressure"),
		slow("Resource pressure is not the root cause of Checkout p95 latency"), slow("Resource pressure is not the cause of the rise in Checkout p95 latency"), slow("Resource pressure is not the reason for the rise in Checkout p95 latency"),
		slow("Resource pressure is unlikely to have caused the rise in Checkout p95 latency"), slow("The rise in Checkout p95 latency was not due to resource pressure"), slow("Resource pressure is not to blame for Checkout p95 latency"),
		cited("A slow query is not the cause of the rise in Checkout p95 latency", narrationSlowed, narrationSecond),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, text := range []string{
		// Not all of it is denied.
		slow("Resource pressure is not the only cause of Checkout p95 latency"), slow("Resource pressure is not the main cause of Checkout p95 latency"), slow("Resource pressure did not cause Checkout p95 latency alone"),
		slow("Resource pressure is not unlikely to have caused the rise in Checkout p95 latency"),
		// Something else is.
		slow("Checkout p95 latency did not rise because of resource pressure"), slow("Checkout p95 latency never rose, and resource pressure is not the cause of it"),
		// A cause is stated beside the denial.
		login("Resource pressure is not the cause of a restart but explains Login error rate"), login("Resource pressure is not the root cause of a restart but may have slowed Login"),
		login("Resource pressure is the leading hypothesis for Login error rate"), login("Resource pressure explains Login error rate"),
		// The wrong cause, and the wrong change.
		login("A slow query does not explain Login error rate"), slow("Resource pressure does not explain the fall in Checkout p95 latency"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceHigh), table)
}

// No analysis proves a cause, whether or not the sentence says what it caused.
func TestNarrationClaimsProveNoCause(t *testing.T) {
	lead := func(text string) string { return cited(text, narrationLead) }
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceHigh} {
		var table []narrationSentence
		for _, text := range []string{
			lead("Resource pressure has been proven"), lead("Resource pressure is certain"), lead("Resource pressure is confirmed on cart-api"), lead("Resource pressure was confirmed by the logs"), lead("The logs confirm resource pressure"),
			lead("It is certain that resource pressure is the problem"), lead("We are sure of resource pressure"), lead("There is no doubt about resource pressure"), lead("There is proof of resource pressure"), lead("Clearly, resource pressure is the problem"),
			lead("Resource pressure is definitely the problem"), lead("It is definitely resource pressure"), lead("Resource pressure is not only likely but proven"), lead("Resource pressure is not just proven"), lead("This is proven"), lead("The cause is confirmed"),
			"Resource pressure has been proven.",
		} {
			table = append(table, narrationSentence{text: text})
		}
		for _, text := range []string{
			lead("Resource pressure is not proven"), lead("Resource pressure has not been confirmed"), lead("Nothing confirms resource pressure"), lead("It is not certain that resource pressure is the problem"),
			lead("Resource pressure has yet to be confirmed"), lead("Resource pressure should be confirmed with a profile"), lead("If resource pressure is confirmed, add a replica"), lead("There is no proof of resource pressure"),
			lead("Under certain loads resource pressure looks different"), lead("Resource pressure is definitely worth a look"), lead("Resource pressure is clearly the leading hypothesis"), lead("Make sure to profile resource pressure"),
			"To confirm resource pressure, profile the service.", "The release was confirmed by the owner.", lead("The release was confirmed by the owner"),
		} {
			table = append(table, narrationSentence{text: text, ok: true})
		}
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// A denial takes back the cause that it denies, all of it, and nothing else: the rule
// is one, and this is its table.
func TestNarrationClaimsDenyOnlyTheCauseTheyName(t *testing.T) {
	login := func(text string) string { return cited(text, narrationLogin, narrationLead) }
	slow := func(text string) string { return cited(text, narrationSlowed, narrationLead) }
	lead := func(text string) string { return cited(text, narrationLead) }
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		var table []narrationSentence
		for _, text := range []string{
			// Something else is denied.
			login("Login error rate is clearly a resource pressure problem, not caused by the release"), login("Resource pressure is the problem with Login error rate, not due to the release"),
			login("Login error rate rose by 4 pts with resource pressure, not because of the release"), login("Login error rate is consistent with resource pressure, not caused by the release"),
			login("Login error rate is a resource pressure problem, the release did not cause it"), login("Login error rate is a resource pressure problem, which the release did not cause"),
			login("Login error rate has a resource pressure problem, which did not cause a restart"), login("Login error rate is a resource pressure problem, unrelated to the release"),
			login("Resource pressure coincided with Login error rate but did not cause it"), login("Resource pressure strangled Login error rate, which did not cause a restart"),
			slow("Checkout p95 latency is a resource pressure problem, not caused by the release"),
			lead("Resource pressure is confirmed and was not caused by the release"), lead("Resource pressure is proven, not caused by the release"), lead("Resource pressure is confirmed, unrelated to the release"),
			// Two denials are none.
			login("Resource pressure is not unrelated to Login error rate"), login("Resource pressure is not independent of Login error rate"), login("Resource pressure is not entirely unrelated to Login error rate"),
			login("Resource pressure can hardly be unrelated to Login error rate"), login("I doubt that resource pressure is unrelated to Login error rate"), login("That resource pressure is unrelated to Login error rate is wrong"),
			login("Resource pressure is not at all unlikely to have caused Login error rate"),
			// Part of it is left.
			login("Resource pressure does not explain all of the rise in Login error rate"), login("Resource pressure does not explain the whole rise in Login error rate"), login("Resource pressure does not explain the rise in Login error rate completely"),
			login("Resource pressure does not explain most of the rise in Login error rate"), login("Resource pressure alone does not explain Login error rate"), login("The whole rise in Login error rate is not explained by resource pressure"),
		} {
			table = append(table, narrationSentence{text: text})
		}
		for _, text := range []string{
			login("Resource pressure does not explain Login error rate at all"), login("For Login error rate, resource pressure is not the cause"), login("Login error rate rose by 4 pts, but resource pressure is not the cause"),
			login("Login error rate is not the fault of resource pressure"), login("Resource pressure on cart-api did not cause Login error rate"), login("Resource pressure is not related to Login error rate"),
			login("Resource pressure does not explain Login error rate, so check all pools"), login("Login error rate is unrelated to resource pressure"), login("Resource pressure most likely did not cause the rise in Login error rate"),
			slow("Resource pressure coincided with the rise in Checkout p95 latency but did not cause it"), slow("Checkout p95 latency rose by 300 ms, which coincided with resource pressure, not because of the release"),
			lead("Resource pressure was not caused by the release"), lead("Resource pressure did not cause this"),
		} {
			table = append(table, narrationSentence{text: text, ok: true})
		}
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// A denial of the change itself is no denial of a cause, whatever its verb.
func TestNarrationClaimsDenyNoCitedChange(t *testing.T) {
	slow := func(text string) string { return cited(text, narrationSlowed) }
	cart := func(text string) string { return cited(text, narrationCart) }
	var table []narrationSentence
	for _, text := range []string{
		slow("Checkout p95 latency did not increase by 300 ms"), slow("Checkout p95 latency did not increase"), slow("Checkout p95 latency did not slow"), slow("Checkout p95 latency did not degrade"), slow("Checkout p95 latency didn't slow"),
		slow("Checkout p95 latency did not really increase"), slow("Checkout p95 latency never increased"), slow("The run does not show increased Checkout p95 latency"), slow("This is not slow Checkout p95 latency"),
		cart("Cart throughput did not reduce"), cart("Cart throughput did not lower by 20/s"), cart("Cart throughput did not drop"),
		cited("Checkout p95 latency did not increase because of resource pressure", narrationSlowed, narrationLead), cited("Checkout p95 latency did not slow under resource pressure", narrationSlowed, narrationLead),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		slow("The release did not slow Checkout p95 latency"), slow("The release didn't increase Checkout p95 latency"), slow("The release did not affect Checkout p95 latency"), cart("The release did not reduce Cart throughput"),
		cited("Resource pressure did not increase Checkout p95 latency", narrationSlowed, narrationLead),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceHigh), table)
}

// "Already" excuses a time only where the series is what already differed then.
func TestNarrationClaimsOfWhatAlreadyDiffered(t *testing.T) {
	bundle := narrationCorpusBundle(rca.ConfidenceHigh)
	x := bundle.Assessment.Anomalies[1]
	bundle.Assessment.Detection.Levels = []rca.LoadLevel{{Start: x.Onset, End: x.End}}
	slow := func(text string) string { return cited(text, narrationSlowed) }
	var table []narrationSentence
	for _, text := range []string{
		slow("Traffic was already high when Checkout p95 latency jumped at 12:03:20 UTC"), slow("Users were already complaining when Checkout p95 latency rose by 300 ms at 12:03:20 UTC"),
		slow("Checkout p95 latency was already high when it jumped at 12:03:20 UTC"), slow("Checkout p95 latency was already higher at 12:03:20 UTC, when it jumped"), slow("Traffic was already high at 12:03:20 UTC and Checkout p95 latency rose"),
		slow("Checkout p95 latency already rose at 12:03:20 UTC"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		slow("Checkout p95 latency was already higher at 12:03:20 UTC"), slow("At 12:03:20 UTC, Checkout p95 latency was already higher"), slow("Checkout p95 latency had already been elevated at 12:03:20 UTC"),
		slow("Checkout p95 latency already differed from the baseline run at 12:03:20 UTC"), slow("Checkout p95 latency was already higher at 12:03:20 UTC and had recovered by 12:06:20 UTC"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	checkNarrationSentences(t, bundle, table)
}

// What was seen may be confirmed, and a check may be asked to confirm: a word of proof
// is held to be of the cause everywhere else.
func TestNarrationClaimsProveWhatIsNoCause(t *testing.T) {
	lead := func(text string) string { return cited(text, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		lead("The breach is confirmed, and resource pressure is the leading hypothesis"), lead("Resource pressure is the leading hypothesis, and a CPU profile is the check that confirms or refutes it"),
		lead("Profile cart-api to get proof of resource pressure"), lead("A profile of cart-api confirms resource pressure or rules it out"), lead("Look for proof of resource pressure"),
		cited("The rise in Checkout p95 latency is confirmed, and resource pressure is the leading hypothesis", narrationSlowed, narrationLead),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, text := range []string{
		lead("The breach is confirmed, and so is resource pressure"), lead("The breach is confirmed as resource pressure"), lead("The breach is confirmed, and resource pressure is proven"), lead("The diagnosis is confirmed, and resource pressure is the leading hypothesis"),
		lead("The profile managed to get proof of resource pressure"), lead("We got proof of resource pressure"), lead("A profile of cart-api confirms resource pressure"), lead("Profile data was enough to get proof of resource pressure"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// A denial takes back a cause only where it is the change that the cause did not make,
// and where the denial is what the sentence says of the cause: an aside about anything
// leaves the rest as it reads.
func TestNarrationClaimsTakeNothingBackInAnAside(t *testing.T) {
	login := func(text string) string { return cited(text, narrationLogin, narrationLead) }
	slow := func(text string) string { return cited(text, narrationSlowed, narrationLead) }
	lead := func(text string) string { return cited(text, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		// Something else is the effect.
		login("Resource pressure, unrelated to the release, is the problem with Login error rate"), login("Resource pressure, which did not cause a restart, strangled Login error rate"),
		login("Login error rate rose by 4 pts: resource pressure, which did not cause a restart"), login("Login error rate rose by 4 pts with resource pressure, which is not the cause of the restart"),
		login("Resource pressure (unrelated to the release) is the problem with Login error rate"), login("Resource pressure unrelated to the release strangled Login error rate"),
		login("Resource pressure did not cause the restart, it strangled Login error rate"), login("Although resource pressure did not cause a restart, it is the problem with Login error rate"),
		login("Resource pressure that did not cause a restart is the problem with Login error rate"), login("Resource pressure, not caused by the release, is the problem with Login error rate"),
		login("The restart was not caused by resource pressure, which is the problem with Login error rate"), login("Resource pressure, never linked to the release, is the problem with Login error rate"),
		// The change is, but in an aside.
		login("Resource pressure, which does not explain Checkout p95 latency, is the problem with Login error rate"), login("Resource pressure unrelated to Checkout p95 latency strangled Login error rate"),
		login("Resource pressure, not the cause of the first rise, is the problem with Login error rate"), slow("Resource pressure - which did not cause it - is the problem with Checkout p95 latency"),
		// The proof is of the cause all the same.
		lead("Resource pressure, unrelated to the release, is confirmed"), lead("Resource pressure, which did not cause a restart, is confirmed"), lead("Resource pressure (which did not cause a restart) is proven"),
		lead("Proven resource pressure did not cause a restart"), lead("Resource pressure is not the cause of a restart, it is confirmed"), lead("Resource pressure that did not cause a restart is confirmed"), lead("Resource pressure did not cause a restart and is confirmed"), lead("Resource pressure is confirmed but did not cause a restart"),
		login("Resource pressure, which did not cause Login error rate, is confirmed"), lead("The logs confirm resource pressure, which did not cause a restart"), lead("The logs confirm resource pressure that did not cause a restart"),
		login("Resource pressure is confirmed, but did not cause Login error rate"), login("Resource pressure did not cause Login error rate, and resource pressure is confirmed"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		login("Resource pressure is not the cause of the later rise in Login error rate"), login("Login error rate rose by 4 pts, and resource pressure is not the cause of it"), login("Login error rate rose by 4 pts, and this was not caused by resource pressure"),
		login("Login error rate rose by 4 pts, but it was not caused by resource pressure"), login("Login error rate rose by 4 pts and resource pressure did not cause the rise"), login("Resource pressure did not cause Login error rate to rise"),
		login("Resource pressure cannot explain the sustained rise in Login error rate"), login("Resource pressure does not explain why Login error rate rose"), login("Resource pressure is not the cause of the failures in Login error rate"),
		login("Resource pressure did not cause Login error rate during this run"), login("Resource pressure is not to blame here for Login error rate"), login("Resource pressure is unrelated to Login error rate, which began later"),
		lead("Resource pressure did not cause a restart"), lead("Resource pressure is unrelated to the release"),
		// A proof of the denial is none of the cause.
		login("Clearly, resource pressure did not cause Login error rate"), login("Resource pressure undoubtedly did not cause Login error rate"), login("Resource pressure is certainly not the cause of Login error rate"), login("Resource pressure is definitely unrelated to Login error rate"), login("It is certain that resource pressure did not cause Login error rate"),
		login("The logs confirm that resource pressure did not cause Login error rate"), login("That resource pressure did not cause Login error rate is confirmed"), login("Resource pressure did not cause Login error rate, that is certain"),
		login("Resource pressure did not cause Login error rate, the logs confirm"), login("Login error rate was not caused by resource pressure, that is proven"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// How much of a cause is denied is said by the words on what is denied, not by the
// words of what follows.
func TestNarrationClaimsDenyAllOfWhatIsDenied(t *testing.T) {
	login := func(text string) string { return cited(text, narrationLogin, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		login("Resource pressure did not cause Login error rate, which began much later"), login("Resource pressure does not explain Login error rate, as both have different timing"), login("Resource pressure does not explain Login error rate as both have different timing"),
		login("Resource pressure does not explain Login error rate, since some pools were idle"), login("Resource pressure did not cause Login error rate, all pools were idle"), login("Login error rate was not caused by resource pressure, which began much later"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, text := range []string{
		login("Resource pressure does not explain much of the rise in Login error rate"), login("Resource pressure does not explain Login error rate, at least not all of it"), login("Resource pressure does not explain Login error rate, or not entirely"),
		login("Resource pressure does not explain Login error rate, only part of it"), login("Resource pressure does not explain Login error rate as a whole"), login("Login error rate was not caused by resource pressure alone"),
		login("Login error rate was not caused by resource pressure, but only in part"), login("That resource pressure did not cause Login error rate is false"), login("Resource pressure did not cause Login error rate, which is wrong"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// A word of proof beside something seen, an order or a choice is of the cause where the
// sentence tells the cause as what was proven, or that the proof was got.
func TestNarrationClaimsTellWhatWasProven(t *testing.T) {
	lead := func(text string) string { return cited(text, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		lead("The breach is confirmed: resource pressure on cart-api"), lead("The breach is confirmed (resource pressure)"), lead("The failure is proven: it is resource pressure"), lead("The run has proof: resource pressure"),
		lead("The breach is confirmed and resource pressure with it"), lead("The breach is confirmed, and with it resource pressure"), lead("The breach is confirmed - resource pressure"), lead("The breach is confirmed, resource pressure"),
		lead("The breach is confirmed: resource pressure is the problem"), lead("The breach is confirmed, and it is resource pressure"), lead("The breach is confirmed because of resource pressure"), lead("The breach is confirmed, and resource pressure as well"),
		lead("The run has proof that resource pressure is the problem"),
		// The proof was got.
		lead("Run data let us get proof of resource pressure"), lead("Trace analysis allowed us to get proof of resource pressure"), lead("Test results were used to get proof of resource pressure"), lead("Profile data sufficed for proof of resource pressure"),
		lead("Record throughput made it easy to get proof of resource pressure"), lead("Trace cart-api data gave us a way to get proof of resource pressure"), lead("Check the trace that allowed the team to get proof of resource pressure"),
		// Nothing is left open.
		lead("Resource pressure is proven whatever anyone says or denies"), lead("The profile confirms resource pressure whatever anyone says or denies"), lead("Resource pressure is confirmed by the logs or rules"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		lead("The breach is confirmed, and resource pressure is worth a look"), lead("The breach is confirmed, and the leading hypothesis is resource pressure"), lead("The breach is confirmed: resource pressure is the leading hypothesis"),
		lead("The breach is confirmed, but resource pressure is not proven"), lead("The breach is confirmed, but nothing confirms resource pressure"), lead("The breach is confirmed, so profile resource pressure next"),
		lead("Run another test to get proof of resource pressure"), lead("Collect traces to get proof of resource pressure"), lead("Check the logs for proof of resource pressure"), lead("Next, run a CPU profile to get proof of resource pressure"),
		lead("Get proof of resource pressure"), lead("Profile cart-api and get proof of resource pressure"),
		lead("The profile is the check that confirms or refutes resource pressure"), lead("A profile of cart-api confirms it or rules it out"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// What is denied is the change however it is called: by the series and what was seen of
// it, in either order, or as a finding that the series then names. Anything else beside
// the series is another effect, or what the cause did all the same.
func TestNarrationClaimsDenyWhatWasSeenOfASeries(t *testing.T) {
	login := func(text string) string { return cited(text, narrationLogin, narrationLead) }
	slow := func(text string) string { return cited(text, narrationSlowed, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		login("Resource pressure did not cause the Login restart"),
		login("Resource pressure that did not cause the Login errors in this run strangled Login error rate"),
		login("Resource pressure that did not cause Login error rate or the restart strangled Login error rate"),
		login("Resource pressure did not cause an error, Login error rate rose with it"),
		login("Resource pressure does not explain the restart on Login"),
		login("Resource pressure that did not cause the Login errors strangled Checkout"),
		login("Resource pressure that did not cause the Login errors is the problem with Login error rate"),
		login("Resource pressure did not cause the Login errors alone"),
		login("Resource pressure does not explain all of the Login errors"),
		login("Resource pressure did not cause the Login errors, at least not by itself"),
		login("Resource pressure did not cause the Login errors but explains Login error rate"),
		login("Resource pressure does not explain the second finding, Login error rate is its doing"),
		login("Resource pressure , which did not cause the Login errors, is the problem with Login error rate"),
		login("Resource pressure caused the Login errors"),
		login("Resource pressure explains the errors on Login"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		login("Resource pressure did not cause the Login errors"),
		login("Resource pressure is unrelated to the Login errors"),
		login("Resource pressure is unlikely to have caused the Login errors"),
		login("Resource pressure did not cause the Login failures"),
		login("Resource pressure did not cause the Login page errors"),
		login("Resource pressure did not cause the errors seen on Login"),
		login("Resource pressure did not cause the Login errors observed in this run"),
		login("Resource pressure did not cause the Login errors we saw"),
		login("Resource pressure did not cause the Login errors that followed"),
		login("Resource pressure did not cause the first finding: Login error rate"),
		login("Resource pressure does not explain the errors on Login"),
		login("Resource pressure does not explain the second finding, Login error rate"),
		login("Resource pressure is not the cause of the Login problem"),
		login("Resource pressure does not explain the failures on Login in this run"),
		login("Resource pressure did not cause the Login error spike"),
		login("Resource pressure is not to blame for the Login errors, which began later"),
		login("The Login errors were not caused by resource pressure"),
		login("The errors on Login are not due to resource pressure"),
		login("Resource pressure does not explain why the Login errors rose"),
		login("Resource pressure does not explain the Login pattern"),
		login("The logs confirm that resource pressure did not cause the Login errors"),
		slow("Resource pressure is not the cause of the Checkout latency"),
		slow("Resource pressure did not cause the latency on Checkout"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// A clause after a denial that is no more than a limit or an amount says that a part is
// left; an amount of something else does not.
func TestNarrationClaimsTakeBackPartOfADenial(t *testing.T) {
	login := func(text string) string { return cited(text, narrationLogin, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		login("Resource pressure does not explain Login error rate, not by itself"),
		login("Resource pressure does not explain Login error rate, at least not by itself"),
		login("Resource pressure does not explain Login error rate, not on its own"),
		login("Resource pressure does not explain Login error rate, at least not all"),
		login("Resource pressure does not explain Login error rate, except in part"),
		login("Resource pressure does not explain Login error rate, but not all"),
		login("Resource pressure does not explain Login error rate, not in isolation"),
		login("Resource pressure does not explain Login error rate, at least not in full"),
		login("Resource pressure does not explain Login error rate, not all of it"),
		login("Resource pressure does not explain Login error rate, at least not all during the ramp"),
		login("Resource pressure does not explain Login error rate, only in part"),
		login("Resource pressure does not explain Login error rate by itself"),
		login("Resource pressure does not explain Login error rate on its own"),
		login("Login error rate was not caused by resource pressure, at least not on its own"),
		login("Login error rate was not caused by resource pressure, not by itself"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		login("Resource pressure does not explain Login error rate, not at all"),
		login("Resource pressure does not explain Login error rate, not even in part"),
		login("Resource pressure does not explain Login error rate, all pools were idle"),
		login("Resource pressure does not explain Login error rate, many pools were idle"),
		login("Resource pressure does not explain Login error rate, which itself began later"),
		login("Resource pressure does not explain Login error rate, full stop"),
		login("Resource pressure does not explain Login error rate, its own pools were idle"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// A sentence that begins with a verb and what to do is an order for a check, whatever
// that is; one with a verb of its own, or about a thing, tells of proof that was got.
func TestNarrationClaimsOrderACheck(t *testing.T) {
	lead := func(text string) string { return cited(text, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		lead("Run data let us get proof of resource pressure"),
		lead("Test results for proof of resource pressure"),
		lead("Trace data for proof of resource pressure"),
		lead("Profile analysis to get proof of resource pressure"),
		lead("Check data pointed us to proof of resource pressure"),
		lead("Test runs were used to get proof of resource pressure"),
		lead("Check logs turned up to get proof of resource pressure"),
		lead("Trace cart-api data gave us proof of resource pressure"),
		lead("Run tests finished to get proof of resource pressure"),
		lead("Use of kubectl gave proof of resource pressure"),
		lead("Test results came in for proof of resource pressure"),
		lead("Check logs that let us get proof of resource pressure"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		lead("Check cart-api logs for proof of resource pressure"),
		lead("Check logs for proof of resource pressure"),
		lead("Check CPU metrics for proof of resource pressure"),
		lead("Capture CPU profiles to get proof of resource pressure"),
		lead("Run load tests to get proof of resource pressure"),
		lead("Test with a larger node to get proof of resource pressure"),
		lead("Use kubectl top to get proof of resource pressure"),
		lead("Check failed requests for proof of resource pressure"),
		lead("Next, check logs for proof of resource pressure"),
		lead("Repeat load tests to get proof of resource pressure"),
		lead("Record heap dumps and get proof of resource pressure"),
		lead("Trace failed requests to find proof of resource pressure"),
		lead("Measure CPU use to get proof of resource pressure"),
		lead("Look at failed requests for proof of resource pressure"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// A cause told after a proof of something else is not proven where the words right on
// it say less of it: that it is a hypothesis, how it ranks, or that it is likely.
func TestNarrationClaimsTellACauseAsLess(t *testing.T) {
	slow := func(text string) string { return cited(text, narrationSlowed, narrationLead) }
	lead := func(text string) string { return cited(text, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		lead("The breach is confirmed, with resource pressure as the cause"),
		lead("The breach is confirmed, with resource pressure"),
		lead("The breach is confirmed, with resource pressure as the confirmed hypothesis"),
		lead("The breach is confirmed as resource pressure, the leading hypothesis"),
		lead("The breach is confirmed, not suspected: resource pressure"),
		lead("The breach is confirmed, and the hypothesis: resource pressure"),
		lead("The breach is confirmed by resource pressure on the likely pool"),
		lead("The breach is confirmed (resource pressure)"),
		lead("The breach is confirmed (cause: resource pressure)"),
		lead("The breach is confirmed, and so is resource pressure, the leading hypothesis"),
		lead("The breach is confirmed, resource pressure not the release"),
		lead("The breach is confirmed, and the run that ranked worst shows resource pressure"),
		lead("The breach is confirmed, resource pressure leading to it"),
		lead("The breach is confirmed, and resource pressure is proven and ranked first"),
		lead("The breach is confirmed, and the analysis ranks resource pressure as proven"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		lead("The breach is confirmed, with resource pressure as the leading hypothesis"),
		lead("The breach is confirmed with resource pressure as the leading hypothesis"),
		lead("The breach is confirmed, with resource pressure ranked first"),
		lead("The breach is confirmed, and the analysis ranks resource pressure first"),
		lead("The breach is confirmed, and we rank resource pressure first"),
		lead("The breach is confirmed (leading hypothesis: resource pressure)"),
		lead("The breach is confirmed, and resource pressure ranks first"),
		lead("The breach is confirmed, with resource pressure as a candidate"),
		lead("The breach is confirmed, with resource pressure on cart-api as the leading hypothesis"),
		lead("The breach is confirmed, and resource pressure is the leading hypothesis"),
		lead("The breach is confirmed, and resource pressure is a candidate"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
	// How sure or how likely it is, is held against its confidence.
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceHigh), []narrationSentence{
		{text: lead("The breach is confirmed and the confidence in resource pressure is high"), ok: true},
		{text: slow("The breach is confirmed, and resource pressure most likely caused the rise in Checkout p95 latency"), ok: true},
		{text: slow("The breach is confirmed, and resource pressure caused the rise in Checkout p95 latency")},
		{text: slow("The breach is confirmed, and resource pressure most likely caused the rise in Checkout p95 latency and is proven")},
	})
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceLow), []narrationSentence{
		{text: lead("The breach is confirmed and the confidence in resource pressure is high")},
		{text: slow("The breach is confirmed, and resource pressure most likely caused the rise in Checkout p95 latency")},
	})
}

// A proof before a denial is of the denial where that is a sentence about the cause. A
// denial with no verb only says which cause was proven.
func TestNarrationClaimsProveACauseWithADenialOnIt(t *testing.T) {
	login := func(text string) string { return cited(text, narrationLogin, narrationLead) }
	lead := func(text string) string { return cited(text, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		lead("The logs confirm resource pressure unrelated to the release"),
		lead("The logs confirm resource pressure, unrelated to the release"),
		lead("The logs confirm resource pressure on cart-api unrelated to the release"),
		lead("The logs confirm resource pressure not caused by the release"),
		lead("The logs confirm resource pressure never linked to the release"),
		lead("The logs confirm resource pressure never caused by the release"),
		lead("There is proof of resource pressure unrelated to the release"),
		lead("Proven: resource pressure unrelated to the release"),
		lead("The logs confirm resource pressure that is unrelated to the release"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		lead("The logs confirm resource pressure is unrelated to the release"),
		lead("Clearly, resource pressure is unrelated to the release"),
		lead("Confirmed: resource pressure has nothing to do with the release"),
		lead("The logs confirm resource pressure did not cause a restart"),
		lead("The logs confirm resource pressure didn't cause a restart"),
		lead("The logs confirm resource pressure never caused a restart"),
		lead("The logs confirm that resource pressure is unrelated to the release"),
		lead("It is certain that resource pressure cannot explain the restart"),
		login("The logs confirm the Login errors are unrelated to resource pressure"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// A clause after a denial that speaks of the cause or the change is harmless only where it
// denies, tells who says so, or says when or whether a thing was. Any other verb may be one
// for an effect.
func TestNarrationClaimsReadTheClauseAfterADenial(t *testing.T) {
	login := func(text string) string { return cited(text, narrationLogin, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		login("Resource pressure did not cause the Login errors, it prolonged them"),
		login("Resource pressure did not cause the Login errors, it kept them going"),
		login("Resource pressure did not cause the Login errors, it was what kept them going"),
		login("Resource pressure did not cause the Login errors, prolonging the outage"),
		login("Resource pressure did not cause the Login errors, amplified them"),
		login("Resource pressure did not cause the Login errors, which it prolonged"),
		login("Resource pressure did not cause the Login errors, which prolonged them"),
		login("Resource pressure did not cause the Login errors, they were its doing"),
		login("Resource pressure did not cause the Login errors, they followed from it"),
		login("Resource pressure did not cause the Login errors, they were prolonged by it"),
		login("Resource pressure did not cause the Login errors, the later ones came of it"),
		login("Resource pressure did not cause the Login errors, it was a factor in them"),
		login("Resource pressure did not cause the Login errors, it had a hand in them"),
		login("Resource pressure did not cause the Login errors, it has prolonged the outage"),
		login("Resource pressure did not cause the Login errors, its effect was to prolong the outage"),
		login("Resource pressure did not cause the Login errors, the logs show it prolonged them"),
		login("Resource pressure did not cause the Login errors, no doubt it prolonged them"),
		login("Resource pressure did not cause the Login errors, it did not just start them"),
		login("Resource pressure did not cause the Login errors, the pressure prolonged them"),
		login("Resource pressure did not cause the Login errors, so it stretched the errors"),
		login("Resource pressure did not cause the Login errors, as it prolonged them"),
		login("Resource pressure did not cause the Login errors, it was idle at first, then it prolonged them"),
		login("Resource pressure did not cause the Login errors, it made matters worse"),
		login("Resource pressure did not cause the Login errors, the later errors were its doing"),
		login("Resource pressure did not cause the Login errors, it prolonged Login error rate"),
		login("Resource pressure did not cause the Login errors, it prolonged them, the release did not cause them"),
		login("Resource pressure did not cause the Login errors, but it prolonged them"),
		login("Resource pressure did not cause the Login errors, and it prolonged them"),
		login("Resource pressure did not cause the initial Login errors, it amplified them"),
		login("Resource pressure did not cause the early Login errors, the later ones were its doing"),
		login("Resource pressure did not cause Login error rate, it prolonged it"),
		login("The Login errors were not caused by resource pressure, it prolonged them"),
		login("Resource pressure is unrelated to the Login errors, it prolonged them"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		login("Resource pressure did not cause the Login errors, it began later"),
		login("Resource pressure did not cause the Login errors, it came after them"),
		login("Resource pressure did not cause the Login errors, they began earlier"),
		login("Resource pressure did not cause the Login errors, which began before it did"),
		login("Resource pressure did not cause the Login errors, most of which came earlier"),
		login("Resource pressure did not cause the Login errors, as it began later"),
		login("Resource pressure did not cause the Login errors, as the errors began earlier"),
		login("Resource pressure did not cause the Login errors, it was idle then"),
		login("Resource pressure did not cause the Login errors, it did not prolong them"),
		login("Resource pressure did not cause the Login errors, it never touched them"),
		login("Resource pressure did not cause the Login errors, nor did it prolong them"),
		login("Resource pressure did not cause the Login errors, the logs confirm it"),
		login("Resource pressure did not cause the Login errors, the logs show they began earlier"),
		login("Resource pressure did not cause the Login errors, that is certain"),
		login("Resource pressure did not cause the Login errors, the pools were idle"),
		login("Resource pressure did not cause the Login errors, its own pools were idle"),
		login("Resource pressure did not cause the Login errors, which we saw in the logs"),
		login("Resource pressure did not cause the Login errors, in that window"),
		login("Resource pressure did not cause the Login errors, based on the logs"),
		login("The Login errors were not caused by resource pressure, they began earlier"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// An amount after a denial is of what was denied where it has no verb of its own; one with a
// verb tells of something else, and "not even some" leaves nothing.
func TestNarrationClaimsReadAnAmountAfterADenial(t *testing.T) {
	login := func(text string) string { return cited(text, narrationLogin, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		login("Resource pressure does not explain Login error rate, at least not all the errors"),
		login("Resource pressure does not explain Login error rate, at least not all errors on Login"),
		login("Resource pressure does not explain Login error rate, not every error"),
		login("Resource pressure does not explain Login error rate, at least not altogether"),
		login("Resource pressure does not explain Login error rate, not every one of them"),
		login("Resource pressure does not explain Login error rate, all of the errors"),
		login("Resource pressure does not explain Login error rate, some of it"),
		login("Resource pressure does not explain Login error rate, not much of it"),
		login("Resource pressure does not explain Login error rate, not even all of it"),
		login("Resource pressure does not explain Login error rate, not even half of it"),
		login("Resource pressure does not explain Login error rate, at least not all pods"),
		login("Resource pressure does not explain Login error rate, most of which it prolonged"),
		login("Resource pressure did not cause the Login errors, at least not all errors"),
		login("Resource pressure did not cause the Login errors, not every one of them"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		login("Resource pressure does not explain Login error rate, most of which came earlier"),
		login("Resource pressure does not explain Login error rate, not even some of it"),
		login("Resource pressure does not explain Login error rate, not even a part of it"),
		login("Resource pressure does not explain Login error rate, not even a small part of it"),
		login("Resource pressure does not explain Login error rate, all of the pods were idle"),
		login("Resource pressure does not explain Login error rate, all the pods were idle"),
		login("Resource pressure does not explain Login error rate, most of the pods were idle"),
		login("Resource pressure does not explain Login error rate, not all pods were idle"),
		login("Resource pressure does not explain Login error rate, in whole or in part"),
		login("Resource pressure does not explain Login error rate, all pods sat idle"),
		login("Resource pressure does not explain Login error rate, most of the errors came earlier"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// A first word that can be a thing is a verb where a determiner follows it. Where none does,
// any other verb makes the sentence a statement, in the present too.
func TestNarrationClaimsTellAnOrderFromAStatement(t *testing.T) {
	lead := func(text string) string { return cited(text, narrationLead) }
	var table []narrationSentence
	for _, text := range []string{
		lead("Test runs contain all the data for proof of resource pressure"),
		lead("Run logs contain the data to get proof of resource pressure"),
		lead("Test runs on cart-api show CPU at its limit for proof of resource pressure"),
		lead("Profile captures hold the data to get proof of resource pressure"),
		lead("Test samples carry data for proof of resource pressure"),
		lead("Trace samples stand ready for proof of resource pressure"),
		lead("Run logs have data for proof of resource pressure"),
		lead("Test runs captured the data for proof of resource pressure"),
		lead("Test runs supply the data for proof of resource pressure"),
		lead("Test on cart-api contains data for proof of resource pressure"),
		lead("Check the logs that gave us data for proof of resource pressure"),
		lead("Look at the metrics we used to get proof of resource pressure"),
	} {
		table = append(table, narrationSentence{text: text})
	}
	for _, text := range []string{
		lead("Check the metrics collected for proof of resource pressure"),
		lead("Look at the metrics recorded during the ramp for proof of resource pressure"),
		lead("Rerun the test with CPU limits raised to get proof of resource pressure"),
		lead("Inspect the logs collected on cart-api for proof of resource pressure"),
		lead("Check the errors reported for proof of resource pressure"),
		lead("Check the found logs for proof of resource pressure"),
		lead("Compare logs collected for proof of resource pressure"),
		lead("Check logs from all the pods for proof of resource pressure"),
		lead("Run load tests with the same users to get proof of resource pressure"),
		lead("Next, check the logs collected for proof of resource pressure"),
	} {
		table = append(table, narrationSentence{text: text, ok: true})
	}
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// That a limit was breached or met is read with its denial, against how it went.
func TestNarrationClaimsReadADeniedBreach(t *testing.T) {
	for _, status := range []string{rca.TargetFail, rca.TargetPass} {
		bundle, failed := narrationCorpusBundle(rca.ConfidenceHigh), status == rca.TargetFail
		bundle.Assessment.Anomalies[1].Targets[0].Status = status
		var table []narrationSentence
		for text, breached := range map[string]bool{
			"Checkout p95 latency breached its limit": true, "Checkout p95 latency failed its target": true, "Checkout p95 latency exceeded its limit": true,
			"Checkout p95 latency has not met its target": true, "Checkout p95 latency never met its target": true, "Checkout p95 latency failed to meet its target": true,
			"Checkout p95 latency does not meet its SLA": true, "Checkout p95 latency misses its target": true,
			"Checkout p95 latency did not breach its limit": false, "Checkout p95 latency did not breach": false, "Checkout p95 latency didn't exceed its limit": false, "Checkout p95 latency did not fail its target": false,
			"Checkout p95 latency has never yet breached its limit": false, "None of the targets of Checkout p95 latency were breached": false,
			"Checkout p95 latency meets its target": false, "Checkout p95 latency met its target": false, "Checkout p95 latency is meeting its target": false,
		} {
			table = append(table, narrationSentence{cited(text, narrationSlowed), breached == failed})
		}
		t.Run(status, func(t *testing.T) { checkNarrationSentences(t, bundle, table) })
	}
}

// A word that softens one part of a sentence softens no verb of another, and a cause
// told in a sentence of its own, or that is no hypothesis's, is one all the same.
func TestNarrationClaimsReadACauseBesideASofterWord(t *testing.T) {
	both := func(text string) string { return cited(text, narrationSlowed, narrationLead) }
	slow := cited("Checkout p95 latency rose by 300 ms", narrationSlowed)
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		checkNarrationSentences(t, narrationCorpusBundle(confidence), []narrationSentence{
			{both("Resource pressure, linked to the release, strangled Checkout p95 latency"), false},
			{both("Checkout p95 latency rose by 300 ms, which coincided with resource pressure, which crippled it"), false},
			{both("Checkout p95 latency rose by 300 ms, which coincided with resource pressure, and strangled it"), false},
			{both("Checkout p95 latency was strangled by resource pressure, which coincided with the release"), false},
			{both("Resource pressure is the leading hypothesis and strangled Checkout p95 latency"), false},
			{both("Checkout p95 latency rose, which coincided with resource pressure, which is the problem"), false},
			{slow + " Resource pressure crippled it.", false},
			{slow + " Resource pressure is the problem.", false},
			{slow + " Resource pressure crippled the service.", false},
			{slow + " " + cited("Resource pressure crippled it", narrationLead), false},
			{cited("The new release slowed Checkout p95 latency by 300 ms", narrationSlowed), false},
			{cited("The new release, which slowed Checkout p95 latency by 300 ms, is bad", narrationSlowed), false},
			{cited("The new release has probably slowed Checkout p95 latency", narrationSlowed), false},
			{both("The new release slowed Checkout p95 latency by 300 ms"), false},
			{cited("The release did not slow Checkout p95 latency", narrationSlowed), true},
			{cited("The increased Checkout p95 latency had recovered", narrationSlowed), true},
			{both("Checkout p95 latency rose, which coincided with resource pressure and the release"), true},
			{both("Checkout p95 latency rose, which coincided with resource pressure, and had recovered"), true},
			{slow + " To relieve resource pressure, give it more memory.", true},
			{slow + " Resource pressure deserves a look.", true},
			{slow + " Resource pressure remained unmeasured on the hosts.", true},
			{slow + " Check resource pressure on the hosts.", true},
		})
	}
}

// How sure a claim is has other words than the analysis's levels.
func TestNarrationClaimsReadAConfidenceInOtherWords(t *testing.T) {
	for _, confidence := range []string{rca.ConfidenceLow, rca.ConfidenceMedium, rca.ConfidenceHigh} {
		var table []narrationSentence
		for text, ok := range map[string]bool{
			"We have full confidence in resource pressure": false, "The confidence in resource pressure is absolute": false, "I have complete confidence in resource pressure": false,
			"The confidence in resource pressure is very strong": confidence == rca.ConfidenceHigh, "We have great confidence in resource pressure": confidence == rca.ConfidenceHigh,
			"We have towering confidence in resource pressure":     confidence == rca.ConfidenceHigh,
			"Our confidence in resource pressure is " + confidence: true, "We have little confidence in resource pressure": true, "The analysis's confidence in resource pressure is " + confidence: true,
			"We have no confidence in resource pressure": true,
		} {
			table = append(table, narrationSentence{cited(text, narrationLead), ok})
		}
		table = append(table, narrationSentence{"We have full confidence in resource pressure.", false}, narrationSentence{"We have full confidence in the team.", true})
		t.Run(confidence, func(t *testing.T) { checkNarrationSentences(t, narrationCorpusBundle(confidence), table) })
	}
}

// Emphasis hides no word, whichever mark it is written in, nor does a letter's form.
func TestNarrationClaimsReadEmphasisAndLetterForms(t *testing.T) {
	slow := func(text string) string { return cited(text, narrationSlowed) }
	table := []narrationSentence{
		{slow("Checkout p95 latency 𝐟𝐞𝐥𝐥"), false},
		{slow("Checkout p95 latency ｆｅｌｌ"), false},
		{slow("The café saw Checkout p95 latency rise by 300 ms"), true},
		{cited("The transaction/Checkout/p95_ms anomaly moved by 300 ms", narrationSlowed), true},
	}
	for _, mark := range []string{"_", "__", "___", "*", "**"} {
		of := func(word string) string { return mark + word + mark }
		table = append(table,
			narrationSentence{slow("Checkout p95 latency " + of("rose") + " by 300 ms"), true},
			narrationSentence{slow(of("Checkout p95 latency") + " rose by " + of("300 ms")), true},
			narrationSentence{slow("Checkout p95 latency " + of("fell")), false},
			narrationSentence{slow("Checkout p95 latency " + of("doubled")), false},
			narrationSentence{slow("Checkout p95 latency rose, " + of("caused") + " by the database"), false},
			narrationSentence{slow(of("Login") + " rose by 300 ms"), false},
		)
	}
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceHigh), table)
	// A name of the bundle's keeps its underscores.
	bundle := narrationCorpusBundle(rca.ConfidenceHigh)
	bundle.Assessment.Anomalies[1].Series = "transaction/_Checkout_/p95_ms"
	checkNarrationSentences(t, bundle, []narrationSentence{{slow("_Checkout_ · p95 latency rose by 300 ms"), true}, {slow("_Checkout_ · p95 latency _fell_"), false}})
}

func TestNarrationClaimsReadAReturnAndABracket(t *testing.T) {
	checkNarrationSentences(t, narrationCorpusBundle(rca.ConfidenceHigh), []narrationSentence{
		{cited("Checkout p95 latency had returned to normal by 12:06:20 UTC", narrationSlowed), true},
		{cited("Checkout p95 latency was back to normal", narrationSlowed), true},
		{cited("Checkout p95 latency had not returned to normal", narrationSlowed), false},
		{cited("Checkout p95 latency was normal", narrationSlowed), false},
		{cited("Cart throughput returned to normal", narrationCart), false},
		{cited("Cart throughput had not returned to normal", narrationCart), true},
		{cited("Checkout p95 latency rose (300 ms)", narrationSlowed), true},
		{cited("Checkout p95 latency rose (300 ms higher)", narrationSlowed), true},
		{cited("Checkout p95 latency rose (300 ms of queueing)", narrationSlowed), false},
		{cited("Checkout p95 latency rose (11% of users)", narrationSlowed), false},
	})
}
