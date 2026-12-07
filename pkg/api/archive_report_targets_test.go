package api

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestReportTargetsDerivedFromDependencies(t *testing.T) {
	accumulator := newRunArchiveNetworkPhaseAccumulator()
	add := func(n int, tx TransactionEvent) {
		for i := 0; i < n; i++ {
			accumulator.merge(tx)
		}
	}
	// Two operations on one host and port are one target.
	add(6, TransactionEvent{Population: "action", ActionName: "Inquire_POST", DependencyType: "soap", DependencyTarget: "csi-perf-t3.test.att.com:38443#InquireCollectionData_POST", DurationMs: 400, ConnectMs: 70})
	add(2, TransactionEvent{Population: "action", ActionName: "Dispatch_POST", DependencyType: "soap", DependencyTarget: "CSI-perf-t3.test.att.com:38443#InquireDispatchWorkOrderList_POST", DurationMs: 600})
	// A transaction row repeats its requests and is not counted.
	add(5, TransactionEvent{Population: "transaction", ActionName: "Inquire", DependencyType: "soap", DependencyTarget: "csi-perf-t3.test.att.com:38443#InquireCollectionData_POST", DurationMs: 450})
	// A URL keeps only its host and port: never user information, path or
	// query.
	add(2, TransactionEvent{Population: "action", ActionName: "login", DependencyType: "http", DependencyTarget: "https://svc-user:hunter2@api.example.com/login?token=abc"})
	// Rows without a target are not targets.
	add(3, TransactionEvent{Population: "action", ActionName: "think"})

	targets := accumulator.targetsResult()
	if len(targets) != 2 {
		t.Fatalf("targets = %+v", targets)
	}
	if got := targets[0]; got.Host != "csi-perf-t3.test.att.com" || got.Port != 38443 || got.Protocol != "soap" || got.Requests != 8 || got.SharePct != 80 {
		t.Fatalf("first target = %+v", got)
	}
	if got := targets[1]; got.Host != "api.example.com" || got.Port != 443 || got.Protocol != "http" || got.Requests != 2 || got.SharePct != 20 {
		t.Fatalf("second target = %+v", got)
	}
	for _, target := range targets {
		if strings.Contains(target.Host, "hunter2") || strings.Contains(target.Host, "svc-user") || strings.Contains(target.Host, "#") || strings.Contains(target.Host, "/") {
			t.Fatalf("target leaks more than its host: %+v", target)
		}
	}

	// More than 20 targets: the rest are summed as "other".
	accumulator = newRunArchiveNetworkPhaseAccumulator()
	for i := 0; i < 25; i++ {
		add(25-i, TransactionEvent{Population: "action", ActionName: "call", DependencyType: "http", DependencyTarget: fmt.Sprintf("host-%02d.internal:8080", i)})
	}
	targets = accumulator.targetsResult()
	if len(targets) != maxArchiveReportTargets+1 {
		t.Fatalf("targets = %d, want %d", len(targets), maxArchiveReportTargets+1)
	}
	if targets[0].Host != "host-00.internal" || targets[0].Requests != 25 || targets[19].Host != "host-19.internal" {
		t.Fatalf("targets are not ordered by requests: %+v", targets[:3])
	}
	other := targets[maxArchiveReportTargets]
	if other.Host != archiveReportTargetOther || other.Requests != 5+4+3+2+1 || other.Port != 0 {
		t.Fatalf("other = %+v", other)
	}
	// Largest remainder: the shares add up to exactly 100.
	var hundredths int64
	for _, target := range targets {
		hundredths += int64(math.Round(target.SharePct * 100))
	}
	if hundredths != 10000 {
		t.Fatalf("shares add up to %d hundredths", hundredths)
	}
	// A real host named "other" stays apart from the summed row.
	if archiveReportTargetOther == "other" {
		t.Fatal("the summed row's label can be a host name")
	}
	// User information ends at the authority's last '@'; a password holding
	// '#' in a target without a scheme cannot leak into the host.
	for target, want := range map[string]archiveTargetKey{
		"user:p#ss@host:443#op": {protocol: "soap", host: "host", port: 443},
		"[::1]":                 {protocol: "soap", host: "::1"},
		// An '@' in the query or path is not user information.
		"https://api.x.com/users?email=a@b.com":  {protocol: "soap", host: "api.x.com", port: 443},
		"https://api.x.com/@me":                  {protocol: "soap", host: "api.x.com", port: 443},
		"api.x.com:8443/u/@handle#op":            {protocol: "soap", host: "api.x.com", port: 8443},
		"user:p#ss@host:443":                     {protocol: "soap", host: "host", port: 443},
		"csi-perf-t3.test.att.com:38443#Inquire": {protocol: "soap", host: "csi-perf-t3.test.att.com", port: 38443},
	} {
		if key, ok := parseArchiveDependencyTarget("soap", target); !ok || key != want {
			t.Fatalf("%q = %+v %v, want %+v", target, key, ok, want)
		}
	}

	if key, ok := parseArchiveDependencyTarget("database", "postgres"); !ok || key.host != "postgres" || key.port != 0 {
		t.Fatalf("bare target = %+v %v", key, ok)
	}
	if key, ok := parseArchiveDependencyTarget("grpc", "[::1]:50051#Service/Method"); !ok || key.host != "::1" || key.port != 50051 {
		t.Fatalf("ipv6 target = %+v %v", key, ok)
	}
	// A zoned IPv6 address is kept without its zone.
	if key, ok := parseArchiveDependencyTarget("http", "[fe80::1%en0]:8080"); !ok || key.host != "fe80::1" || key.port != 8080 {
		t.Fatalf("zoned target = %+v %v", key, ok)
	}
	if key, ok := parseArchiveDependencyTarget("http", "fe80::1%en0"); !ok || key.host != "fe80::1" {
		t.Fatalf("bare zoned target = %+v %v", key, ok)
	}
	// Malformed user information is dropped, never reported as a host.
	for _, target := range []string{"https://u:p/w#x@host/", "user:p/ss@host", "a:b:c"} {
		if key, ok := parseArchiveDependencyTarget("soap", target); ok {
			t.Fatalf("%q = %+v", target, key)
		}
	}
	if _, ok := parseArchiveDependencyTarget("soap", "#OnlyAnOperation"); ok {
		t.Fatal("an operation alone is not a target")
	}
	if accumulator := newRunArchiveNetworkPhaseAccumulator(); accumulator.targetsResult() != nil {
		t.Fatal("no requests must give no targets")
	}
}
