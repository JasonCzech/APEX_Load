package rca

import (
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
)

// LimitationFDRNotApplied: changes were not held against what as many series
// show by chance.
const LimitationFDRNotApplied = "fdr_not_applied"

// LimitationFDRCorrelated: some of the changes kept are of series that wander, of
// which chance explains more than the level says.
const LimitationFDRCorrelated = "fdr_correlated"

// chanceCorrelated is how alike neighbouring buckets are from where on the chance
// given to an unchanging series is several times too small
// (TestChanceOfUnchangingSeriesIsHonest).
const chanceCorrelated = 0.6

// wanderSigmas is how many standard errors from noise that is not alike at all a
// series is said to wander. Few buckets tell neither.
const wanderSigmas = 2.0

// leastKept is the least share of a correlation that taking lines out of a short
// level is taken to leave of it.
const leastKept = .25

// minChance is the least chance the null table is trusted to tell apart.
const minChance = 1e-9

// DetectionTests is what became of one family of series: the symptoms, or the
// possible causes.
type DetectionTests struct {
	Family string `json:"family"`
	// Tested counts the tests, one per series and scope, and Untested the
	// series looked at with none: no level of theirs had a baseline. Skipped are
	// those never looked at, as a limit of the analysis was reached first, here or
	// where its evidence was read (DetectionInput.LeftOut).
	// Series of events are judged by count and are in none.
	Tested   int `json:"tested"`
	Untested int `json:"untested"`
	Skipped  int `json:"skipped,omitempty"`
	// Rejected counts the changes set aside (Anomaly.FDRRejected). Of the tests
	// that passed, about a share Level at most is chance; a symptom's change that
	// breached a limit is kept though it did not pass.
	Rejected int     `json:"rejected"`
	Level    float64 `json:"level"`
}

// levelTest is how far a series strayed from its baseline in one level.
type levelTest struct {
	series, scope string
	// strayed is the furthest it did (reference.strayed), short excursions
	// apart, over tested buckets against a baseline that began with
	// baselineBuckets.
	strayed                 float64
	tested, baselineBuckets int
	// patternP is the least chance of a pattern found in it, 0 for none.
	patternP float64
	// shared over power is how alike neighbouring buckets are (correlate), over
	// lined buckets around lines straight lines; noise is what the baseline's
	// vary by.
	shared, power, noise float64
	lined, lines         int
}

// spreadFreedom is how much a robust spread knows, in degrees of freedom per
// bucket.
const spreadFreedom = 0.4

// scoreRun is a run of scores to one side: how many, their sum and that of
// their squares.
type scoreRun struct{ n, sum, squares float64 }

func (r *scoreRun) add(x float64) {
	r.n, r.sum, r.squares = r.n+1, r.sum+x, r.squares+x*x
}

// strayed is how many standard errors the mean of a run of scores is from the
// baseline's, on the scale of a normal score. The baseline's own buckets are as
// uncertain as the run's, and so is its spread: a few that happened to agree
// make any later one look far off. Either the run's own spread counts with it,
// which is as good as more baseline where the run is flat, or the baseline's
// stands alone, worth only what so few buckets know: a change that climbs, falls
// or jumps about does not vary by chance. The larger is taken, and the null table
// is of that. A spread that a floor replaced is held to both.
func (r reference) strayed(run scoreRun) float64 {
	if run.sum <= 0 || r.buckets == 0 {
		return 0
	}
	apart := run.sum / run.n / math.Sqrt(1/run.n+1/float64(r.buckets))
	of, known := r.spread/r.scale, spreadFreedom*float64(r.buckets)
	normal := func(variance, freedom float64) float64 {
		if variance <= 0 {
			return apart
		}
		return math.Min(apart, math.Sqrt(freedom*math.Log1p(apart*apart/variance/freedom)))
	}
	freedom := known + run.n - 1
	pooled := normal((known*of*of+math.Max(0, run.squares-run.sum*run.sum/run.n))/freedom, freedom)
	if of <= 0 {
		return pooled
	}
	return math.Max(pooled, normal(of*of, known))
}

// correlation is the lag-1 autocorrelation of a level's noise. Each line taken
// out of it hides some, which is given back, and a standard error is added: noise
// taken for less alike than it is makes chance changes look real.
func (t levelTest) correlation() float64 {
	if t.power <= 0 || t.lined == 0 {
		return 0
	}
	alike, _ := t.alike()
	return math.Min(1, alike+math.Sqrt((1-alike*alike)/float64(t.lined)))
}

// alike is the lag-1 autocorrelation with what the lines hid given back, and the
// standard error it has of noise that is not alike at all.
func (t levelTest) alike() (alike, deviation float64) {
	lost := float64(t.lines) / float64(t.lined)
	kept := math.Max(1-3*lost, leastKept)
	return math.Max(0, math.Min(1, (t.shared/t.power+2*lost)/kept)), 1 / math.Sqrt(float64(t.lined)) / kept
}

// wanders reports whether each bucket of a level is seen to be much like the one
// before, as opposed to possibly being so.
func (t levelTest) wanders() bool {
	if t.power <= 0 || t.lined == 0 {
		return false
	}
	alike, deviation := t.alike()
	return alike >= chanceCorrelated && alike >= wanderSigmas*deviation
}

// chance is that of straying so far, or of a pattern as clear, with nothing
// changed.
func (t levelTest) chance(null *nullTable) float64 {
	return lesser(null.chance(t), t.patternP)
}

// controlDiscoveries marks the changes that as many series would show by
// chance. Each series and scope is one test: the least chance of any of its
// levels, times how many there were. The Benjamini-Hochberg procedure keeps the
// tests of a family that hold at most a share FDRLevel of chance ones. A
// symptom that breached a limit matters whatever its chance. skipped are the
// series detection never came to, or was not given.
func (o *detectOutput) controlDiscoveries(series, skipped []Series, targets []Target) ([]DetectionTests, *Limitation) {
	null := cmp.Or(o.null, nullScores())
	if stale := null.stale(o.params); stale || o.params.FDRLevel <= 0 {
		return nil, &Limitation{Code: LimitationFDRNotApplied, Detail: "the chance of a change this large is not known for these detection parameters, so none was set aside as chance"}
	}
	type key struct{ series, scope string }
	family := make(map[string]string, len(series))
	tested, wanders := map[string]bool{}, map[key]bool{}
	out := []DetectionTests{{Family: RoleSymptom, Level: o.params.FDRLevel}, {Family: RoleCause, Level: o.params.FDRLevel}}
	familyOf := func(s Series) int {
		if s.eventRule() != "" {
			return -1
		}
		return slices.IndexFunc(out, func(t DetectionTests) bool { return t.Family == s.role() })
	}
	for _, s := range series {
		if i := familyOf(s); i >= 0 {
			family[s.ID] = out[i].Family
		}
	}
	for _, s := range skipped {
		if i := familyOf(s); i >= 0 {
			out[i].Skipped++
		}
	}
	chances, levels := map[key]float64{}, map[key]int{}
	for _, t := range o.tests {
		if family[t.series] == "" {
			continue
		}
		k := key{t.series, t.scope}
		chances[k] = lesser(chances[k], math.Max(t.chance(null), minChance))
		levels[k]++
		wanders[k] = wanders[k] || t.wanders()
		tested[t.series] = true
	}
	kept := map[key]bool{}
	for i := range out {
		var of []key
		for k := range chances {
			if family[k.series] == out[i].Family {
				chances[k] = math.Min(1, chances[k]*float64(levels[k]))
				of = append(of, k)
			}
		}
		slices.SortFunc(of, func(a, b key) int {
			if chances[a] != chances[b] {
				if chances[a] < chances[b] {
					return -1
				}
				return 1
			}
			return strings.Compare(a.series+"\x00"+a.scope, b.series+"\x00"+b.scope)
		})
		last := -1
		for rank, k := range of {
			if chances[k] <= o.params.FDRLevel*float64(rank+1)/float64(len(of)) {
				last = rank
			}
		}
		for _, k := range of[:last+1] {
			kept[k] = true
		}
		out[i].Tested = len(of)
		for id, of := range family {
			if of == out[i].Family && !tested[id] {
				out[i].Untested++
			}
		}
	}
	breaches, unsure := breachingWays(targets), map[string]bool{}
	for i := range o.anomalies {
		a := &o.anomalies[i]
		of := family[a.Series]
		if k := (key{a.Series, a.Scope}); kept[k] && wanders[k] {
			unsure[a.Series] = true
		}
		if of == "" || kept[key{a.Series, a.Scope}] || of == RoleSymptom && breaches(*a) {
			continue
		}
		a.FDRRejected = true
		out[slices.IndexFunc(out, func(t DetectionTests) bool { return t.Family == of })].Rejected++
	}
	if len(unsure) > 0 {
		return out, &Limitation{Code: LimitationFDRCorrelated, Detail: fmt.Sprintf("%d of the series whose changes were kept wander slowly, each bucket much like the one before: chance explains such changes more often than the %.0f%% held for all", len(unsure), 100*o.params.FDRLevel)}
	}
	return out, nil
}

// splitChance separates the changes chance explains from the rest, each in
// order.
func splitChance(anomalies []Anomaly) (found, chance []Anomaly) {
	found = make([]Anomaly, 0, len(anomalies))
	for _, a := range anomalies {
		if a.FDRRejected {
			chance = append(chance, a)
		} else {
			found = append(found, a)
		}
	}
	return found, chance
}

// nullTable is how far series in which nothing changes stray, by scope, how
// many buckets their baseline and their level have, and how alike neighbouring
// buckets are. TestNullTable simulates it with the detector itself.
type nullTable struct {
	// Params are the detection parameters it was simulated with.
	Params       string               `json:"params"`
	Baselines    []float64            `json:"baselines"`
	Lengths      []float64            `json:"lengths"`
	Correlations []float64            `json:"correlations"`
	Scopes       map[string][]nullRow `json:"scopes"`
}

// nullRow is one cell: the scores that shares nullShares of series reach, and
// the tail past the last, a generalized Pareto distribution of the Scale and
// Shape.
type nullRow struct {
	Reached [len(nullShares)]float64 `json:"reached"`
	Scale   float64                  `json:"scale"`
	Shape   float64                  `json:"shape"`
}

var nullShares = [...]float64{.5, .2, .1, .05}

//go:embed fdr_null.json
var nullTableFile []byte

var nullScores = sync.OnceValue(func() *nullTable {
	var t nullTable
	if json.Unmarshal(nullTableFile, &t) != nil {
		return &nullTable{}
	}
	return &t
})

func nullTableDigest() string {
	sum := sha256.Sum256(nullTableFile)
	return hex.EncodeToString(sum[:6])
}

// nullParams are the parameters the scores of an unchanged series depend on. The
// floors are none of them: a scale that a floor replaced is held to its own spread
// too (reference.strayed), and the table is simulated without one.
func nullParams(p DetectParams) string {
	return fmt.Sprintf("k=%g h=%g spike=%g/%d/%g quiet=%g mad=%g baseline=%d..%d confirm=%d recover=%d admit=%g start=%d/%s tail=%d freedom=%g",
		p.K, p.H, p.SpikeH, p.SpikeBuckets, p.SpikeReturn, p.QuietH, p.MADScale, p.MinBaselineBucketsFloor, p.MaxBaselineBuckets, p.ConfirmBuckets, p.RecoveryBuckets, float64(baselineAdmitZ),
		p.MinBaselineBuckets, p.MinBaselineSpan, p.TailBuckets, float64(spreadFreedom))
}

func (t *nullTable) stale(p DetectParams) bool {
	cells := len(t.Baselines) * len(t.Lengths) * len(t.Correlations)
	return cells == 0 || t.Params != nullParams(p) || len(t.Scopes[ScopeTime]) != cells || len(t.Scopes[ScopeLoad]) != cells
}

// chance is that of an unchanged series straying as far as a level did. It is
// read between the cells around it, on logarithmic scales, and at the edge of
// the table past it; a longer level has as many more chances.
func (t *nullTable) chance(of levelTest) float64 {
	baseline, atBaseline := between(t.Baselines, float64(of.baselineBuckets), math.Log)
	length, atLength := between(t.Lengths, float64(of.tested), math.Log)
	alike, atAlike := between(t.Correlations, of.correlation(), func(v float64) float64 { return v })
	rows, sum := t.Scopes[of.scope], 0.0
	for corner := range 8 {
		weight, index := 1.0, 0
		for axis, at := range [3]struct {
			low, size int
			share     float64
		}{{baseline, len(t.Baselines), atBaseline}, {length, len(t.Lengths), atLength}, {alike, len(t.Correlations), atAlike}} {
			cell, share := at.low, 1-at.share
			if corner>>axis&1 == 1 {
				cell, share = min(at.low+1, at.size-1), at.share
			}
			weight, index = weight*share, index*at.size+cell
		}
		if weight > 0 {
			sum += weight * math.Log(math.Max(rows[index].chance(of.strayed), 1e-300))
		}
	}
	longer := math.Max(1, float64(of.tested)/t.Lengths[len(t.Lengths)-1])
	return math.Min(1, math.Exp(sum)*longer)
}

// between finds a value on an axis: the cell below it, and how far it is to the
// next.
func between(axis []float64, value float64, scale func(float64) float64) (int, float64) {
	if value <= axis[0] {
		return 0, 0
	}
	for i := 1; i < len(axis); i++ {
		if value < axis[i] {
			return i - 1, (scale(value) - scale(axis[i-1])) / (scale(axis[i]) - scale(axis[i-1]))
		}
	}
	return len(axis) - 1, 0
}

func (r nullRow) chance(score float64) float64 {
	last := len(nullShares) - 1
	if past := score - r.Reached[last]; past >= 0 {
		if r.Shape < 1e-6 {
			return nullShares[last] * math.Exp(-past/r.Scale)
		}
		return nullShares[last] * math.Pow(1+r.Shape*past/r.Scale, -1/r.Shape)
	}
	from, share := 0.0, 1.0
	for i, reached := range r.Reached {
		if score < reached {
			return share * math.Pow(nullShares[i]/share, (score-from)/(reached-from))
		}
		from, share = reached, nullShares[i]
	}
	return share
}
