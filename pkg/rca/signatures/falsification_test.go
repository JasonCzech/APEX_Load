package signatures

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/rca/internal/constcheck"
)

func cause(kind string, connected bool) Observation {
	return Observation{AnomalyID: "cause", Series: "series/" + kind, Kind: kind, Direction: Increase, PeakZ: 8, Order: Precedes, Connected: connected}
}

// The three answers: what is connected moved, all of it stayed as it was, or
// nothing connected was measured well enough to say.
func TestFalsify(t *testing.T) {
	flat := Availability{Any: true, Connected: true, ConnectedSeries: []string{"a/cpu"}}
	with := func(change func(*Availability)) Availability {
		a := flat
		change(&a)
		return a
	}
	elsewhere := []Observation{cause(KindCPU, false)}
	for name, tc := range map[string]struct {
		cpu      Availability
		observed []Observation
		status   string
		refs     []string
	}{
		"connected and moved":            {flat, []Observation{cause(KindCPU, true)}, FalsificationHolds, []string{"cause"}},
		"only another moved":             {flat, elsewhere, FalsificationFails, []string{"a/cpu"}},
		"nothing connected measured":     {Availability{Any: true}, elsewhere, FalsificationNotChecked, nil},
		"not judged through the window":  {with(func(a *Availability) { a.Unjudged = true }), elsewhere, FalsificationNotChecked, nil},
		"partly cut":                     {with(func(a *Availability) { a.Partial = true }), elsewhere, FalsificationNotChecked, nil},
		"at its limit all along":         {with(func(a *Availability) { a.Held = "at its limit" }), elsewhere, FalsificationNotChecked, nil},
		"its limit unknown":              {with(func(a *Availability) { a.NoLimit = true }), elsewhere, FalsificationNotChecked, nil},
		"moved the other way":            {with(func(a *Availability) { a.Down = true }), elsewhere, FalsificationNotChecked, nil},
		"moved too early":                {with(func(a *Availability) { a.EarlierUp = time.Minute }), elsewhere, FalsificationNotChecked, nil},
		"moved too little":               {with(func(a *Availability) { a.SlightConnected = true }), elsewhere, FalsificationNotChecked, nil},
		"moved only after the symptom":   {flat, append([]Observation{{AnomalyID: "late", Kind: KindCPU, Direction: Increase, Order: Follows, Connected: true}}, elsewhere...), FalsificationNotChecked, nil},
		"another kind moved, unmeasured": {Availability{}, []Observation{cause(KindMemory, false)}, FalsificationNotChecked, nil},
	} {
		ctx := Context{Symptom: latencySymptom(), Available: map[string]Availability{KindCPU: tc.cpu}, Observations: tc.observed}
		r := Result{}
		for _, o := range tc.observed {
			if o.Order != Follows {
				r.Supporting = append(r.Supporting, o)
			}
		}
		got := ResourcePressure.Falsify(ctx, r)
		if got.Status != tc.status || !slices.Equal(got.References, tc.refs) || got.Reason == "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// What was not measured there is said beside what stayed as it was.
	got := ResourcePressure.Falsify(Context{Available: map[string]Availability{KindCPU: flat}}, Result{Supporting: elsewhere})
	if !slices.Equal(got.Kinds, []string{KindCPU, KindMemory}) || !strings.Contains(got.Reason, "nothing measured memory") {
		t.Errorf("%+v", got)
	}
}

// Every signature's check is not met where its evidence moved, or says what no
// run by itself can tell; a healthy control, whose evidence stayed as it was,
// supports nothing and so has no hypothesis to check.
func TestEverySignatureHasACheck(t *testing.T) {
	for _, s := range All() {
		if s.Name == CapacityLimit.Name || s.Name == ChangeIntroduced.Name {
			if s.DisproofNeeds == "" {
				t.Errorf("%s: no other run is asked for", s.Name)
			}
			continue
		}
		indicator := s.Indicators[0]
		ctx := Context{Symptom: symptomFor(s), Available: availableFor(s, indicator.Kind)}
		if r := s.Judge(ctx); r.Verdict == Supported {
			t.Errorf("%s is supported by nothing", s.Name)
		}
		o := cause(indicator.Kind, true)
		if indicator.Direction != "" {
			o.Direction = indicator.Direction
		}
		o.AtBound, o.Placed, o.Beside, o.Replicas = true, true, besideFor(s), &ReplicaGap{Short: true, ReadyFor: time.Minute}
		ctx.Symptom.Recovered, ctx.Observations = true, []Observation{o}
		r := s.Judge(ctx)
		r.PhaseExplained = true
		got, want := s.Falsify(ctx, r), FalsificationHolds
		if s.DisproofNeeds != "" {
			want = FalsificationNotChecked
		}
		if got.Status != want || got.Reason == "" || strings.HasSuffix(got.Reason, ".") {
			t.Errorf("%s: %+v, want %s", s.Name, got, want)
		}
	}
}

func TestFalsifyByMoreThanMovement(t *testing.T) {
	replicas := func(ready time.Duration) []Observation {
		o := cause(KindReplicasDesired, true)
		o.Replicas = &ReplicaGap{Short: true, ReadyFor: ready}
		return []Observation{o}
	}
	threads, queue := cause(KindThreads, true), cause(KindThreadQueue, true)
	full := threads
	full.AtBound = true
	for name, tc := range map[string]struct {
		sig       Signature
		r         Result
		recovered bool
		want      string
	}{
		"ended once they were ready":         {AutoscalingLag, Result{Supporting: replicas(time.Minute)}, true, FalsificationHolds},
		"lasted long after they were ready":  {AutoscalingLag, Result{Supporting: replicas(10 * time.Minute)}, true, FalsificationFails},
		"the load level ended first":         {AutoscalingLag, Result{Supporting: replicas(time.Minute)}, false, FalsificationNotChecked},
		"never ready":                        {AutoscalingLag, Result{Supporting: replicas(0)}, true, FalsificationNotChecked},
		"threads at their bound":             {ThreadExhaustion, Result{Supporting: []Observation{full}}, true, FalsificationHolds},
		"work waited for a thread":           {ThreadExhaustion, Result{Supporting: []Observation{queue}}, true, FalsificationHolds},
		"threads, their bound unknown":       {ThreadExhaustion, Result{Supporting: []Observation{threads}}, true, FalsificationNotChecked},
		"the bytes account for the download": {PayloadGrowth, Result{Supporting: []Observation{cause(KindPayloadSize, true)}, PhaseExplained: true}, true, FalsificationHolds},
		"or do not":                          {PayloadGrowth, Result{Supporting: []Observation{cause(KindPayloadSize, true)}, PhaseContradicted: true}, true, FalsificationNotChecked},
		"lag beside an unmeasured queue":     {BrokerBacklog, Result{Supporting: []Observation{cause(KindConsumerLag, true)}}, true, FalsificationNotChecked},
	} {
		if got := tc.sig.Falsify(Context{Symptom: Observation{Recovered: tc.recovered}}, tc.r); got.Status != tc.want {
			t.Errorf("%s: %+v, want %s", name, got, tc.want)
		}
	}
}

// A symptom that gave way to a larger change did not end with its load level.
func TestFalsifyScalingOfASupersededSymptom(t *testing.T) {
	o := cause(KindReplicasDesired, true)
	o.Replicas = &ReplicaGap{Short: true, ReadyFor: time.Minute}
	got := AutoscalingLag.Falsify(Context{Symptom: Observation{Superseded: true}}, Result{Supporting: []Observation{o}})
	if got.Status != FalsificationNotChecked || strings.Contains(got.Reason, "load changed") || !strings.Contains(got.Reason, "larger change") {
		t.Errorf("%+v", got)
	}
}

// A check settles nothing by a cause that was long over while the symptom went
// on; a queue that drained meanwhile is what its check looks for.
func TestFalsifyWhenTheCauseEndedFirst(t *testing.T) {
	over := func(kind string, by time.Duration) Observation {
		o := cause(kind, true)
		o.AnomalyID, o.Outlasted = kind+by.String(), by
		return o
	}
	again := over(KindQueueDepth, 0)
	again.Order = Follows
	watched := map[string]Availability{KindQueueDepth: {Any: true, Connected: true}}
	for name, tc := range map[string]struct {
		sig  Signature
		ctx  Context
		r    []Observation
		want string
	}{
		"a wait that ended with it":        {DatabaseWait, Context{}, []Observation{over(KindDBWait, time.Minute)}, FalsificationHolds},
		"a wait that ended long before it": {DatabaseWait, Context{}, []Observation{over(KindDBWait, 49*time.Minute)}, FalsificationNotChecked},
		"one of two lasted":                {DatabaseWait, Context{}, []Observation{over(KindDBWait, 49*time.Minute), over(KindDBWait, 0)}, FalsificationHolds},
		"the queue drained":                {BrokerBacklog, Context{Available: watched}, []Observation{over(KindQueueDepth, 49*time.Minute)}, FalsificationFails},
		"the queue lasted":                 {BrokerBacklog, Context{Available: watched}, []Observation{over(KindQueueDepth, time.Minute)}, FalsificationHolds},
		"the queue filled again":           {BrokerBacklog, Context{Available: watched, Observations: []Observation{again}}, []Observation{over(KindQueueDepth, 49*time.Minute)}, FalsificationNotChecked},
		"the queue was not watched on":     {BrokerBacklog, Context{Available: map[string]Availability{KindQueueDepth: {Any: true, Connected: true, Unjudged: true}}}, []Observation{over(KindQueueDepth, 49*time.Minute)}, FalsificationNotChecked},
	} {
		if got := tc.sig.Falsify(tc.ctx, Result{Supporting: tc.r}); got.Status != tc.want || len(got.References) == 0 {
			t.Errorf("%s: %+v, want %s", name, got, tc.want)
		}
	}
}

// Whether pods ran on a node is what node pressure's check asks. A cluster-wide
// source bound to a dependency connects every node's conditions to it, and says
// nothing of that.
func TestNodePressureIsCheckedOnlyWherePlacementIsKnown(t *testing.T) {
	bound, placed := cause(KindNodeCondition, true), cause(KindNodeCondition, true)
	placed.AnomalyID, placed.Placed = "placed", true
	atLimit := State{ID: "state", Series: "node", Kind: KindNodeCondition, Connected: true}
	placedLimit := atLimit
	placedLimit.Placed = true
	for name, tc := range map[string]struct {
		r    Result
		want string
		refs []string
	}{
		"only its source": {Result{Supporting: []Observation{bound}}, FalsificationNotChecked, []string{"cause"}},
		"the pods' node":  {Result{Supporting: []Observation{placed}}, FalsificationHolds, []string{"placed"}},
		"both":            {Result{Supporting: []Observation{bound, placed}}, FalsificationHolds, []string{"placed"}},
		"a state":         {Result{States: []State{atLimit}}, FalsificationNotChecked, []string{"state"}},
		"a placed state":  {Result{States: []State{atLimit, placedLimit}}, FalsificationHolds, []string{"state"}},
	} {
		if got := NodePressure.Falsify(Context{}, tc.r); got.Status != tc.want || !slices.Equal(got.References, tc.refs) {
			t.Errorf("%s: %+v", name, got)
		}
		if len(tc.r.States) > 0 {
			if got := NodePressure.FalsifyState(nil, tc.r); got.Status != tc.want {
				t.Errorf("%s throughout: %+v", name, got)
			}
		}
	}
}

func TestFalsifyState(t *testing.T) {
	near, elsewhere := State{ID: "near", Series: "a/pool", Kind: KindPool, Connected: true}, State{ID: "other", Series: "b/pool", Kind: KindPool}
	for name, tc := range map[string]struct {
		pool   Levels
		states []State
		want   string
	}{
		"connected at its limit":       {Levels{Connected: true, Saturated: []State{near}}, []State{near}, FalsificationHolds},
		"only another at its limit":    {Levels{Connected: true, Clear: []string{"room"}}, []State{elsewhere}, FalsificationFails},
		"connected, its level unclear": {Levels{Connected: true, Unsettled: []string{"near"}}, []State{elsewhere}, FalsificationNotChecked},
		"nothing connected to go by":   {Levels{Saturated: []State{elsewhere}}, []State{elsewhere}, FalsificationNotChecked},
		"nothing measured":             {Levels{}, nil, FalsificationNotChecked},
	} {
		if got := PoolExhaustion.FalsifyState(map[string]Levels{KindPool: tc.pool}, Result{States: tc.states}); got.Status != tc.want {
			t.Errorf("%s: %+v, want %s", name, got, tc.want)
		}
	}
}

func TestEverySignatureHasAPlaybook(t *testing.T) {
	names := map[string]bool{}
	for _, s := range All() {
		names[s.Name] = true
		p := PlaybookOf(s.Name)
		if p.Owner == "" || len(p.Checks) < 2 || len(p.Fixes) == 0 {
			t.Errorf("%s: %+v", s.Name, p)
		}
		for _, c := range p.Checks {
			if c.Kind == "" || c.Role == "" || c.Text == "" || strings.ToLower(c.Text[:1]) != c.Text[:1] || strings.HasSuffix(c.Text, ".") {
				t.Errorf("%s: %+v", s.Name, c)
			}
		}
	}
	if len(playbooks) != len(names) {
		t.Errorf("%d playbooks for %d signatures", len(playbooks), len(names))
	}
}

// Advice is no part of what is judged; how a check is judged is.
// A number that shapes a judgement and is not in the fingerprint can change
// while the engine keeps its name.
func TestEveryNumberIsInTheFingerprint(t *testing.T) {
	for _, name := range constcheck.Missing(t, ".", "Fingerprint") {
		t.Errorf("%s is in no fingerprint", name)
	}
}

func TestFingerprintLeavesPlaybooksOut(t *testing.T) {
	before, book := Fingerprint(), playbooks["retries"]
	playbooks["retries"] = Playbook{Owner: "someone else"}
	same := Fingerprint()
	playbooks["retries"] = book
	if same != before {
		t.Error("a playbook's wording changes the fingerprint")
	}
	Retries.DisproofNeeds = "another run"
	changed := Fingerprint()
	Retries.DisproofNeeds = ""
	if changed == before || Fingerprint() != before {
		t.Error("how a check is judged does not change the fingerprint")
	}
}
