package rca

import "time"

// DetectParamsVersion identifies the onset-detection parameters an assessment
// used. Change it whenever a value below changes; WP3.9 recalibrates them on
// the calibration split only.
//
// detect.v4 added event series (SeriesDevice: a device's app crashes per
// bucket), judged by count rather than CUSUM, and EventFloor.
// detect.v5 judges series longer than their point budget on wider buckets
// instead of only their start, and marks what it did not judge.
// detect.v6 judges detail series, which rank last for the series budget and
// the anomaly cap, gives response sizes their own floors, and scales rates and
// means of few requests by their sampling error (SamplingErrors). It judges
// every kind of discrete event by count: rare ones as device crashes were,
// noisy ones against their usual number per bucket. A latency is scaled by its
// upper spread too, and its buckets weigh by their results.
// detect.v7 compares a symptom with several earlier runs where enough are
// comparable: the middle of what each usually had, by how far it varies within
// a run and between them. It takes a higher alarm for an onset, keeps
// excursions of two buckets, also finds bursts, changes of spread and slower
// tails (Pattern), and sets aside what as many series would show by chance.
// detect.v8 ends a dip of completions that was still open at the end of its span
// where they were back as before it, though they kept leaving the band.
// detect.v9 scales a provider's series by its longer side, as detect.v6 does a
// latency by its upper one, and says when a change kept is of a series that wanders.
// Either side is measured with TailBuckets beyond it, so that a change that began
// among a short baseline's buckets does not become its scale.
const DetectParamsVersion = "detect.v9"

// DetectParams are onset detection's starting values.
type DetectParams struct {
	Version string `json:"version"`
	// MADScale turns a median absolute deviation into a normal standard
	// deviation.
	MADScale float64 `json:"mad_scale"`
	// The robust scale is never below RelativeFloor of the baseline median
	// or a unit floor: LatencyFloorMs for latency, ErrorRateFloorPct
	// (percentage points) for error rates and ThroughputFloor (per second)
	// for throughput. A series of another unit falls back to UnitFloor only
	// when its baseline has no spread and a zero median.
	//
	// A latency's scale is also at least how far its UpperSpread quantile is
	// above the median: the p95 of a few results strays further up than down,
	// which the median deviation does not see. On healthy lognormal latencies
	// of 3 to 60 results a second it leaves a quarter of the false onsets at
	// worst and mostly under a tenth, and still finds a rise of 30%. A provider's
	// series may stray further to either side, as pauses, waits and hit ratios do,
	// so its scale is at least the longer of the two.
	UpperSpread float64 `json:"upper_spread"`
	// TailBuckets is how many baseline buckets lie beyond that quantile at least:
	// in a baseline of fewer than 12 a lower one is taken, and in one of 5 none.
	// Two of 5 is also as many as the median deviation withstands.
	TailBuckets       int     `json:"tail_buckets"`
	RelativeFloor     float64 `json:"relative_floor"`
	LatencyFloorMs    float64 `json:"latency_floor_ms"`
	ErrorRateFloorPct float64 `json:"error_rate_floor_pct"`
	ThroughputFloor   float64 `json:"throughput_floor_per_s"`
	UnitFloor         float64 `json:"unit_floor"`
	// PayloadRelativeFloor and PayloadFloorBytes are those floors for a
	// dependency's mean response size.
	PayloadRelativeFloor float64 `json:"payload_relative_floor"`
	PayloadFloorBytes    float64 `json:"payload_floor_bytes"`
	// BacklogFloor is the robust scale's floor, in messages, for a queue's
	// depth and a consumer's lag: a few messages waiting are no backlog.
	BacklogFloor float64 `json:"backlog_floor_messages"`
	// ScoreFloor is the robust scale's floor for unitless scores (layout
	// shift): a change well below it builds no onset.
	ScoreFloor float64 `json:"score_floor"`
	// SamplingErrors is how many standard errors of a bucket's own value a
	// rate or mean of counted requests (Series.Dispersion, Series.Noise) is
	// scaled by at least: one retry among ten requests is no change of a 1%
	// rate.
	SamplingErrors float64 `json:"sampling_errors"`
	// EventFloor scales an event series' anomalies (SeriesDevice: a
	// device's app crashes per bucket): a burst's peak z is its largest
	// count over EventFloor, so one crash scores 1/EventFloor.
	EventFloor float64 `json:"event_floor"`
	// A noisy event series (EventsNoisy: error logs) has an onset where its
	// count per bucket passes the usual one by EventNoiseSigmas times the
	// square root of that (or its robust spread, when larger) plus
	// EventNoiseMargin, and is at least EventMinCount. Two buckets in a row
	// confirm it, or one that passes by EventSurge times as much: over
	// hours, chance alone passes the first in some single bucket.
	EventNoiseSigmas float64 `json:"event_noise_sigmas"`
	EventNoiseMargin float64 `json:"event_noise_margin"`
	EventMinCount    float64 `json:"event_min_count"`
	EventSurge       float64 `json:"event_surge"`
	// Two-sided CUSUM on robust z-scores: K is the allowance, H the alarm an
	// onset needs. A bucket that alone adds SpikeH starts an excursion, and a
	// baseline takes no more buckets while the CUSUM is at QuietH or over, so
	// that a slow drift is not absorbed before it reaches H.
	K      float64 `json:"cusum_k"`
	H      float64 `json:"cusum_h"`
	SpikeH float64 `json:"spike_h"`
	QuietH float64 `json:"quiet_h"`
	// MinBaselineBuckets must precede the first tested bucket of a series on
	// the run's own grid. A coarser series (a provider polled every 30 s or
	// 60 s) needs only as many buckets as span MinBaselineSpan, never fewer
	// than MinBaselineBucketsFloor: ten 60 s buckets would hold back every
	// provider onset for ten minutes of each level, and a series not judged
	// is no evidence at all. The in-run baseline stops growing at
	// MaxBaselineBuckets, so a slow drift is measured against the level's
	// start rather than absorbed. A larger cap estimates the baseline better:
	// on healthy synthetic series 120 buckets give about a third of the false
	// onsets 30 do.
	MinBaselineBuckets      int           `json:"min_baseline_buckets"`
	MinBaselineBucketsFloor int           `json:"min_baseline_buckets_floor"`
	MinBaselineSpan         time.Duration `json:"min_baseline_span_ns"`
	MaxBaselineBuckets      int           `json:"max_baseline_buckets"`
	// ConfirmBuckets consecutive buckets beyond K, the first of which brought
	// the CUSUM to H or alone added SpikeH, declare an onset once it is at H;
	// RecoveryBuckets within K end it. An excursion of at most SpikeBuckets is a spike;
	// it is over once a bucket is within K, or within SpikeReturn of how far it
	// went, so that noise after it is not taken for more of it.
	ConfirmBuckets  int     `json:"confirm_buckets"`
	RecoveryBuckets int     `json:"recovery_buckets"`
	SpikeBuckets    int     `json:"spike_buckets"`
	SpikeReturn     float64 `json:"spike_return"`
	// PatternP is the chance, over all of a level, below which a pattern other
	// than a step is one.
	PatternP float64 `json:"pattern_p"`
	// Bursts are at least BurstMin excursions in BurstWindow buckets, more than
	// chance gives at the baseline's own rate of them or BurstMinRate a bucket.
	BurstMin     int     `json:"burst_min"`
	BurstWindow  int     `json:"burst_window"`
	BurstMinRate float64 `json:"burst_min_rate"`
	// A series varies more when the spread of SpreadWindow buckets in a row is
	// SpreadRatio times the baseline's, about the same middle.
	SpreadWindow int     `json:"spread_window"`
	SpreadRatio  float64 `json:"spread_ratio"`
	// TailSamples are the results buckets are pooled to before their p99 is
	// compared.
	TailSamples int `json:"tail_samples"`
	// FDRLevel is the share of chance changes allowed among those kept, for
	// symptoms and for causes.
	FDRLevel float64 `json:"fdr_level"`
	// LevelSettle is how much of each load level is skipped. The archive's
	// steady spans already exclude it; it is recorded so an assessment
	// states the rule it was built under.
	LevelSettle time.Duration `json:"level_settle_ns"`
	// LevelTolerance is how far two loads may differ and still be the same
	// level.
	LevelTolerance float64 `json:"level_tolerance"`
	// A gap longer than MaxGapBuckets resets the CUSUM.
	MaxGapBuckets int `json:"max_gap_buckets"`
	// Output bounds; the largest effects are kept.
	MaxAnomalies int `json:"max_anomalies"`
	MaxSpikes    int `json:"max_spikes"`
}

// DefaultDetectParams are the plan's starting values.
var DefaultDetectParams = DetectParams{
	Version:  DetectParamsVersion,
	MADScale: 1.4826, UpperSpread: 0.9, TailBuckets: 2, RelativeFloor: 0.05, LatencyFloorMs: 5, ErrorRateFloorPct: 0.5, ThroughputFloor: 0.1, UnitFloor: 1, PayloadRelativeFloor: 0.1, PayloadFloorBytes: 1024, BacklogFloor: 10, ScoreFloor: 0.01, SamplingErrors: 2, EventFloor: 0.1,
	EventNoiseSigmas: 3, EventNoiseMargin: 1, EventMinCount: 5, EventSurge: 2,
	K: 0.5, H: 8, SpikeH: 5, QuietH: 5,
	MinBaselineBuckets: 10, MinBaselineBucketsFloor: 5, MinBaselineSpan: 5 * time.Minute, MaxBaselineBuckets: 120,
	ConfirmBuckets: 3, RecoveryBuckets: 3, SpikeBuckets: 2, SpikeReturn: 0.2,
	PatternP: 0.001, BurstMin: 3, BurstWindow: 30, BurstMinRate: 0.01, SpreadWindow: 10, SpreadRatio: 2, TailSamples: 1000,
	FDRLevel:    0.1,
	LevelSettle: 30 * time.Second, LevelTolerance: 0.05,
	MaxGapBuckets: 3,
	MaxAnomalies:  500, MaxSpikes: 200,
}

// minBaseline is the baseline buckets a series needs before its buckets are
// judged: MinBaselineBuckets, or for a series whose bucket is wide, enough
// buckets to span MinBaselineSpan, never fewer than MinBaselineBucketsFloor.
func (p DetectParams) minBaseline(s Series) int { return p.BaselineBuckets(s.Bucket) }

// BaselineBuckets is minBaseline for a series of the given bucket.
func (p DetectParams) BaselineBuckets(bucket time.Duration) int {
	minimum := p.MinBaselineBuckets
	if bucket > 0 && p.MinBaselineSpan > 0 {
		if span := int((p.MinBaselineSpan + bucket - 1) / bucket); span < minimum {
			minimum = span
		}
	}
	if p.MinBaselineBucketsFloor > 0 && minimum < p.MinBaselineBucketsFloor {
		minimum = p.MinBaselineBucketsFloor
	}
	return max(minimum, 1)
}
