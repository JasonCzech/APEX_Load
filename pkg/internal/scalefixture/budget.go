package scalefixture

import (
	"flag"
	"testing"
	"time"
)

// SeedBudget is a generous bound on seeding a size, opening the store once
// (boot backfills) and, on PostgreSQL, VACUUM ANALYZE, measured on the
// baseline machine with headroom: S under 5 s, M under 20 s, L under 4 min.
func (s Size) SeedBudget() time.Duration {
	switch s.Name {
	case "L":
		return 8 * time.Minute
	case "M":
		return 2 * time.Minute
	}
	return time.Minute
}

// BenchmarkBudget bounds seeding plus one full benchmark run of a size at the
// iteration counts the baseline uses.
func (s Size) BenchmarkBudget() time.Duration {
	switch s.Name {
	case "L":
		return 25 * time.Minute
	case "M":
		return 8 * time.Minute
	}
	return 3 * time.Minute
}

// processStart approximates when the test binary started, which is when go
// test's -timeout clock starts: package variables initialize before any test.
var processStart = time.Now()

// RequireTimeBudget fails tb before any seeding when the test binary's
// deadline leaves less than need. A test that hits go test's -timeout panics,
// and a panic skips Cleanup, which would leak a seeded PostgreSQL schema of up
// about 6 GB at L. A testing.T reports its deadline; a benchmark has none, so
// its deadline is processStart plus the -test.timeout value.
func RequireTimeBudget(tb testing.TB, need time.Duration) {
	tb.Helper()
	var deadline func() (time.Time, bool)
	if withDeadline, ok := tb.(interface{ Deadline() (time.Time, bool) }); ok {
		deadline = withDeadline.Deadline
	}
	remaining, bounded := remainingTime(deadline, testTimeout(), processStart, time.Now())
	if bounded && remaining < need {
		tb.Fatalf("this run needs about %s but the test deadline is %s away; pass -timeout 0 (or at least %s) so go test cannot panic mid-run and skip the cleanup that drops the fixture",
			need.Round(time.Second), remaining.Round(time.Second), (need + time.Minute).Round(time.Minute))
	}
}

// remainingTime is how long the run has left at now, and false when nothing
// bounds it. deadline is the testing.T deadline when there is one; otherwise
// timeout (0 means none) counts from start, so time already spent on earlier
// tests and benchmarks in the same binary is subtracted.
func remainingTime(deadline func() (time.Time, bool), timeout time.Duration, start, now time.Time) (time.Duration, bool) {
	if deadline != nil {
		at, set := deadline()
		return at.Sub(now), set
	}
	if timeout <= 0 {
		return 0, false
	}
	return timeout - now.Sub(start), true
}

// testTimeout reads go test's -test.timeout flag; 0 when absent or off.
func testTimeout() time.Duration {
	timeout := flag.Lookup("test.timeout")
	if timeout == nil {
		return 0
	}
	getter, ok := timeout.Value.(flag.Getter)
	if !ok {
		return 0
	}
	limit, _ := getter.Get().(time.Duration)
	return limit
}
