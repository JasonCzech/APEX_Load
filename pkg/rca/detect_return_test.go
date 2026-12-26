package rca

import (
	"testing"
	"time"
)

// completions is a transaction's completions per second on one-second buckets.
func completions(values []float64) Series {
	s := onSeconds(detectSeries("transaction/checkout/throughput", values))
	s.Kind, s.Unit = SeriesThroughput, "1/s"
	return s
}

func repeating(n int, values ...float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = values[i%len(values)]
	}
	return out
}

func secondLevel(n int) []LoadLevel {
	return []LoadLevel{{Start: detectStart, End: detectStart.Add(time.Duration(n) * time.Second), VUsers: 7}}
}

// Completions that keep to a pattern are never three times in a row in band of
// their median. A dip among them still ends when it does. One followed by another
// in the same level is held open up to that, as before.
func TestADipOfAPatternedRateRecovers(t *testing.T) {
	for name, pattern := range map[string][]float64{"7,7,6": {7, 7, 6}, "20,20,19": {20, 20, 19}, "constant": {7}} {
		for _, dips := range [][]int{{100}, {100, 260}} {
			values := repeating(400, pattern...)
			for _, at := range dips {
				for i := at; i < at+5; i++ {
					values[i] = pattern[0] * .3
				}
			}
			anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(values)}})
			if len(anomalies) != len(dips) {
				t.Errorf("%s: %d changes for %d dips: %+v", name, len(anomalies), len(dips), anomalies)
				continue
			}
			for i, a := range anomalies {
				began, ended, over := a.Onset.Sub(detectStart), a.End.Sub(detectStart), dips[i]+5
				held := name != "constant" && i+1 < len(dips)
				if held {
					over = dips[i+1]
				}
				if a.Recovered == held || a.Superseded != held || a.Direction != DirectionDecrease || !held && a.Effect > -pattern[0]*.5 ||
					(began-time.Duration(dips[i])*time.Second).Abs() > time.Second || (ended-time.Duration(over)*time.Second).Abs() > 2*time.Second {
					t.Errorf("%s: the dip at %d s is %+v", name, dips[i], a)
				}
			}
		}
	}
}

// Completions are back once they were for as long as they were down, each bucket
// counted once.
func TestADipIsOverAfterAsLongAsItLasted(t *testing.T) {
	for _, down := range []int{30, 60} {
		for after, recovered := range map[int]bool{down - 1: false, down: true} {
			values := append(append(repeating(201, 7, 7, 6), repeating(down, 2)...), repeating(after, 7, 7, 6)...)
			anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(len(values)), Series: []Series{completions(values)}})
			if len(anomalies) != 1 || anomalies[0].Recovered != recovered {
				t.Errorf("%d s down, %d s back: %+v", down, after, anomalies)
			}
		}
	}
}

// What follows a dip must be no shorter than a baseline takes, and as before on
// average: completions that stay lower, or have only just come back, are not back.
func TestADipThatIsNotSeenToEndStaysOpen(t *testing.T) {
	for name, after := range map[string][]float64{
		"lower by one in three": repeating(195, 7, 6, 6), "lower by one in ten": repeating(195, 7, 6, 6, 7, 6, 7, 7, 6, 7, 6), "eight seconds": repeating(8, 7, 7, 6),
	} {
		values := append(append(repeating(200, 7, 7, 6), repeating(5, 2)...), after...)
		anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(len(values)), Series: []Series{completions(values)}})
		if len(anomalies) != 1 || anomalies[0].Recovered || !anomalies[0].End.Equal(detectStart.Add(time.Duration(len(values))*time.Second)) {
			t.Errorf("%s: %+v", name, anomalies)
		}
	}
}

// A change that stays stays open, however small beside one request, and so does
// an outage.
func TestARateThatStaysAwayStaysOpen(t *testing.T) {
	for name, test := range map[string]struct {
		before, after []float64
		effect        float64
	}{
		"7 to 6":           {[]float64{7}, []float64{6}, -1},
		"200 to 185":       {[]float64{200, 201, 199}, []float64{185, 186, 184}, -15},
		"7 to nothing":     {[]float64{7, 7, 6}, []float64{0}, -7},
		"1 to nothing":     {[]float64{1}, []float64{0}, -1},
		"one in 2 to none": {[]float64{1, 0}, []float64{0}, 0},
	} {
		values := append(repeating(200, test.before...), repeating(200, test.after...)...)
		anomalies, _, _ := detect(t, DetectionInput{Levels: secondLevel(400), Series: []Series{completions(values)}})
		if len(anomalies) != 1 || anomalies[0].Recovered || anomalies[0].Direction != DirectionDecrease || (anomalies[0].Onset.Sub(detectStart)-200*time.Second).Abs() > 2*time.Second {
			t.Errorf("%s: %+v", name, anomalies)
			continue
		}
		if a := anomalies[0]; test.effect != 0 && (a.Effect > test.effect*.8 || a.Effect < test.effect*1.2) {
			t.Errorf("%s: effect %g", name, a.Effect)
		}
	}
}
