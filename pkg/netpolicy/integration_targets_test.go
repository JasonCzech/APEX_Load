package netpolicy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

type fakeTargetDNS struct {
	calls int
	addrs []netip.Addr
	err   error
}

func (f *fakeTargetDNS) lookup(context.Context, string, string) ([]netip.Addr, error) {
	f.calls++
	return f.addrs, f.err
}

func TestIntegrationTargetResolverCache(t *testing.T) {
	now := time.Now()
	dns := &fakeTargetDNS{addrs: []netip.Addr{netip.MustParseAddr("10.0.0.5")}}
	resolver := newIntegrationTargetResolver(dns.lookup)
	resolver.now = func() time.Time { return now }
	check := func(step string, wantAddrs, wantCalls int, wantFresh bool) {
		t.Helper()
		addrs, fresh, err := resolver.resolve(context.Background(), "Evil.example")
		if err != nil || len(addrs) != wantAddrs || fresh != wantFresh || dns.calls != wantCalls {
			t.Fatalf("%s: addrs=%v fresh=%v err=%v calls=%d, want %d addrs, fresh=%v, %d calls", step, addrs, fresh, err, dns.calls, wantAddrs, wantFresh, wantCalls)
		}
	}
	check("first lookup", 1, 1, true)
	dns.addrs, dns.err = nil, errors.New("nxdomain")
	check("cached answer", 1, 1, true)
	now = now.Add(integrationTargetPositiveTTL)
	check("failed refresh keeps the private address in force", 1, 2, false)
	check("failure is cached", 1, 2, false)
	now = now.Add(integrationTargetNegativeTTL)
	check("failure is retried after its shorter lifetime", 1, 3, false)
	now = now.Add(integrationTargetStaleTTL)
	check("old answer is dropped", 0, 4, false)
	dns.addrs, dns.err = []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	now = now.Add(integrationTargetNegativeTTL)
	check("recovers", 1, 5, true)
}

func TestIntegrationTargetResolverIsBounded(t *testing.T) {
	resolver := newIntegrationTargetResolver((&fakeTargetDNS{err: errors.New("nxdomain")}).lookup)
	for i := range integrationTargetCacheEntries + 50 {
		if _, _, err := resolver.resolve(context.Background(), fmt.Sprintf("host-%d.example", i)); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(resolver.entries); got > integrationTargetCacheEntries {
		t.Fatalf("cache holds %d entries, limit %d", got, integrationTargetCacheEntries)
	}
}

// An answer that is no longer fresh must not satisfy env-strict, and in env it
// still applies the policy and says that the current address is unknown.
func TestStaleTargetAnswer(t *testing.T) {
	for _, tc := range []struct {
		name, addr string
		strict     bool
		wantErr    string
		wantLogs   int
	}{
		{"env public", "93.184.216.34", false, "", 1},
		{"env private", "10.0.0.5", false, "blocked by network policy", 0},
		{"env-strict public", "93.184.216.34", true, "APEXLOAD_INTEGRATION_PROXY=env-strict", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			dns := &fakeTargetDNS{addrs: []netip.Addr{netip.MustParseAddr(tc.addr)}}
			rt := newIntegrationProxyRoundTripper(&http.Transport{}, nil,
				IntegrationProxyPolicy{AllowTargetAddr: func(_ string, addr netip.Addr) bool { return IsPublicAddr(addr) }}, dns.lookup)
			rt.strict = tc.strict
			rt.targets.now = func() time.Time { return now }
			logs := 0
			rt.skipLog.warn = func(string, ...any) { logs++ }
			fresh := rt.validateTargetPreConnect(context.Background(), "name.example")
			if (fresh == nil) != (tc.addr == "93.184.216.34") || logs != 0 {
				t.Fatalf("fresh answer: err=%v logs=%d", fresh, logs)
			}
			dns.addrs, dns.err = nil, errors.New("nxdomain")
			now = now.Add(integrationTargetPositiveTTL)
			err := rt.validateTargetPreConnect(context.Background(), "name.example")
			if (err == nil) != (tc.wantErr == "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("stale answer: err = %v, want %q", err, tc.wantErr)
			}
			if logs != tc.wantLogs {
				t.Fatalf("stale answer logged %d times, want %d", logs, tc.wantLogs)
			}
		})
	}
}

func TestIntegrationTargetResolverSharesEntryAcrossTrailingDotAndCase(t *testing.T) {
	now := time.Now()
	dns := &fakeTargetDNS{addrs: []netip.Addr{netip.MustParseAddr("10.0.0.5")}}
	resolver := newIntegrationTargetResolver(dns.lookup)
	resolver.now = func() time.Time { return now }
	if _, _, err := resolver.resolve(context.Background(), "evil.example"); err != nil {
		t.Fatal(err)
	}
	dns.addrs, dns.err = nil, errors.New("nxdomain")
	now = now.Add(integrationTargetPositiveTTL)
	if addrs, fresh, err := resolver.resolve(context.Background(), "EVIL.example."); err != nil || fresh || len(addrs) != 1 {
		t.Fatalf("addrs=%v fresh=%v err=%v, want the remembered private address", addrs, fresh, err)
	}
}

func TestIntegrationTargetResolverEvictsPublicAnswersFirst(t *testing.T) {
	now := time.Now()
	dns := &fakeTargetDNS{}
	resolver := newIntegrationTargetResolver(dns.lookup)
	resolver.now = func() time.Time { return now }
	add := func(host, addr string) {
		t.Helper()
		now = now.Add(time.Millisecond)
		dns.addrs = []netip.Addr{netip.MustParseAddr(addr)}
		if _, _, err := resolver.resolve(context.Background(), host); err != nil {
			t.Fatal(err)
		}
	}
	has := func(host string) bool { _, ok := resolver.entries[host]; return ok }
	add("private.example", "10.0.0.5") // the oldest entry
	for i := range integrationTargetCacheEntries {
		add(fmt.Sprintf("public-%d.example", i), "93.184.216.34")
	}
	if !has("private.example") || has("public-0.example") || !has("public-1.example") {
		t.Fatalf("private=%v public-0=%v public-1=%v, want only the oldest public entry evicted", has("private.example"), has("public-0.example"), has("public-1.example"))
	}
	for i := range integrationTargetCacheEntries - 1 {
		add(fmt.Sprintf("private-%d.example", i), "10.0.0.6")
	}
	add("late-public.example", "93.184.216.34")
	if !has("private.example") || has("late-public.example") {
		t.Fatal("a public answer displaced a private one")
	}
	add("late-private.example", "10.0.0.7")
	if has("private.example") || !has("late-private.example") || len(resolver.entries) != integrationTargetCacheEntries {
		t.Fatalf("a private answer must displace the oldest private one; %d entries", len(resolver.entries))
	}
}

// The clients are rebuilt often, so the cache and the log limit must be shared.
func TestWrapIntegrationTransportSharesResolverAndLogger(t *testing.T) {
	t.Setenv(IntegrationProxyEnv, "env")
	rt, ok := WrapIntegrationTransport(&http.Transport{}, IntegrationProxyPolicy{}).(*integrationProxyRoundTripper)
	if !ok || rt.targets != defaultIntegrationTargets || rt.skipLog != defaultUnresolvedTargetLogger {
		t.Fatal("a wrapped client has its own target cache or log limiter")
	}
}

func TestIntegrationTargetResolverIgnoresShortDeadlineAndCanceledLookups(t *testing.T) {
	calls := 0
	resolver := newIntegrationTargetResolver(func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		calls++
		<-ctx.Done()
		return nil, ctx.Err()
	})
	short, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, fresh, err := resolver.resolve(short, "slow.example"); err != nil || fresh {
		t.Fatalf("short deadline: fresh=%v err=%v", fresh, err)
	}
	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, _, err := resolver.resolve(canceled, "slow.example"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
	if calls != 2 || len(resolver.entries) != 0 {
		t.Fatalf("calls=%d entries=%d; a caller's own deadline must not be cached for others", calls, len(resolver.entries))
	}
}

func TestUnresolvedTargetWarningIsRateLimitedAndHoldsNoURL(t *testing.T) {
	now := time.Now()
	var lines []string
	logger := newUnresolvedTargetLogger()
	logger.now = func() time.Time { return now }
	logger.warn = func(msg string, args ...any) { lines = append(lines, msg+" "+fmt.Sprint(args...)) }

	proxyURL, _ := url.Parse("http://proxy-user:proxy-pass@10.0.0.5:3128")
	rt := newIntegrationProxyRoundTripper(&http.Transport{}, func(*url.URL) (*url.URL, error) { return proxyURL, nil },
		IntegrationProxyPolicy{Integration: "webhook", AllowTargetAddr: func(_ string, addr netip.Addr) bool { return IsPublicAddr(addr) }},
		(&fakeTargetDNS{err: errors.New("nxdomain")}).lookup)
	rt.skipLog = logger
	check := func(host string) {
		t.Helper()
		if err := rt.validateTargetPreConnect(context.Background(), host); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		check("one.example")
	}
	check("two.example")
	if len(lines) != 2 || !strings.Contains(lines[0], "webhook") || !strings.Contains(lines[0], "one.example") {
		t.Fatalf("lines = %q, want one per host naming the integration", lines)
	}
	now = now.Add(unresolvedTargetLogInterval)
	check("one.example")
	if len(lines) != 3 || !strings.Contains(lines[2], "suppressed_since_last 2") && !strings.Contains(lines[2], "suppressed_since_last2") {
		t.Fatalf("lines = %q, want a third line that counts 2 suppressed", lines)
	}

	// The whole request path logs the host only.
	canceled, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "http://user:target-pass@three.example/path?token=query-secret", nil).WithContext(canceled)
	_, _ = rt.RoundTrip(req)
	if len(lines) != 4 {
		t.Fatalf("lines = %q, want a line for three.example", lines)
	}
	for _, secret := range []string{"proxy-pass", "target-pass", "query-secret", "/path"} {
		if strings.Contains(lines[3], secret) {
			t.Fatalf("log line %q contains %q", lines[3], secret)
		}
	}

	for i := range unresolvedTargetLogEntries * 2 {
		logger.skipped("flood", fmt.Sprintf("host-%d.example", i))
	}
	if got := len(logger.last); got > unresolvedTargetLogEntries+1 {
		t.Fatalf("logger tracks %d hosts, limit %d", got, unresolvedTargetLogEntries)
	}
	summaries := func() (found []string) {
		for _, line := range lines {
			if strings.Contains(line, "too many unresolved integration targets") {
				found = append(found, line)
			}
		}
		return found
	}
	if got := summaries(); len(got) != 1 {
		t.Fatalf("%d summary lines for hosts over the limit, want 1: %q", len(got), got)
	}
	// While the listed hosts stay active, the next summary counts what it hides.
	now = now.Add(unresolvedTargetLogInterval - time.Second)
	for _, state := range logger.last {
		state.at = now
	}
	logger.last[unresolvedTargetLogOverflow].at = now.Add(-unresolvedTargetLogInterval)
	logger.skipped("flood", "late.example")
	if got := summaries(); len(got) != 2 || !strings.Contains(got[1], "late.example") || logger.last[unresolvedTargetLogOverflow].suppressed != 0 {
		t.Fatalf("summaries = %q, want a second one naming late.example", got)
	}
}

func TestReverseGeneratorProxyMode(t *testing.T) {
	for value, want := range map[string]string{"": "env", "env": "env", " OFF ": "off"} {
		t.Setenv(ReverseGeneratorProxyEnv, value)
		if got, err := ReverseGeneratorProxyMode(); err != nil || got != want {
			t.Errorf("%q = %q, %v, want %q", value, got, err, want)
		}
	}
	t.Setenv(ReverseGeneratorProxyEnv, "http://user:secret@proxy")
	if _, err := ReverseGeneratorProxyMode(); err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), ReverseGeneratorProxyEnv) {
		t.Fatalf("err = %v, want one that names the setting without its value", err)
	}
}
