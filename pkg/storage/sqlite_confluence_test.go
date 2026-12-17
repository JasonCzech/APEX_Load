package storage

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestConfluenceConnectionValidationAndSecretDisclosure(t *testing.T) {
	base := ConfluenceConnection{ID: "conn", ProjectID: "project", Name: "Wiki", Enabled: true, SiteURL: "https://example.atlassian.net/wiki", Email: "writer@example.com", SpaceID: "42", ParentPageID: "100", TokenSecretName: "wiki-token"}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	if base.SiteURL != "https://example.atlassian.net" {
		t.Fatalf("normalized URL = %q", base.SiteURL)
	}
	encoded, _ := json.Marshal(base)
	if strings.Contains(string(encoded), "wiki-token") {
		t.Fatal("secret reference disclosed in JSON")
	}
	for _, site := range []string{"http://example.atlassian.net", "https://user:pass@example.atlassian.net", "https://example.atlassian.net/wiki?q=1", "https://example.atlassian.net/other"} {
		candidate := base
		candidate.SiteURL = site
		if err := candidate.Validate(); err == nil {
			t.Errorf("unsafe site %q accepted", site)
		}
	}
	incomplete := base
	incomplete.TokenSecretName = ""
	if err := incomplete.Validate(); err == nil {
		t.Fatal("enabled connection without token accepted")
	}
	incomplete.Enabled = false
	incomplete.AutoPublish = false
	if err := incomplete.Validate(); err != nil {
		t.Fatalf("incomplete draft: %v", err)
	}
	invalidID := base
	invalidID.ParentPageID = "abc"
	if err := invalidID.Validate(); err == nil {
		t.Fatal("non-numeric parent ID accepted")
	}
}

func TestConfluencePublicationLifecycleAndArchiveEnqueue(t *testing.T) {
	store, err := NewSQLiteStore(t.TempDir() + "/confluence.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	for _, id := range []string{"project-a", "project-b"} {
		if err := store.SaveProject(&Project{ID: id, Name: id, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	c := &ConfluenceConnection{ID: "conn-a", ProjectID: "project-a", Name: "Wiki", Enabled: true, SiteURL: "https://example.atlassian.net", Email: "writer@example.com", SpaceID: "42", ParentPageID: "100", TokenSecretName: "wiki-token", AutoPublish: true}
	if err := store.CreateConfluenceConnection(c); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateConfluenceConnectionHealth(c.ID, c.ProjectID, "connected", "Parent page verified", now, c.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if listed, err := store.ListConfluenceConnections("project-b"); err != nil || len(listed) != 0 {
		t.Fatalf("cross-project list: %v, %v", listed, err)
	}
	other := *c
	other.ID = "conn-b"
	if err := store.CreateConfluenceConnection(&other); err == nil {
		t.Fatal("second auto default accepted")
	}
	loaded, err := store.GetConfluenceConnection(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	prior := loaded.UpdatedAt
	loaded.Name = "New name"
	loaded.LastCheckedAt, loaded.LastCheckStatus, loaded.LastCheckMessage = nil, "", ""
	if changed, err := store.UpdateConfluenceConnectionIfUnchanged(loaded, prior); err != nil || !changed {
		t.Fatalf("update: %v, %v", changed, err)
	}
	if refreshed, err := store.GetConfluenceConnection(c.ID); err != nil || refreshed.LastCheckStatus != "" || refreshed.LastCheckedAt != nil {
		t.Fatalf("edited connection retained stale health: %v, %v", refreshed, err)
	}
	if err := store.UpdateConfluenceConnectionHealth(c.ID, c.ProjectID, "connected", "Stale test", now, prior); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stale health update = %v, want sql.ErrNoRows", err)
	}
	if changed, err := store.UpdateConfluenceConnectionIfUnchanged(loaded, prior); err != nil || changed {
		t.Fatalf("stale update: %v, %v", changed, err)
	}
	if err := store.SaveTest(&TestRecord{ID: "run-a", ProjectID: "project-a", Name: "Run", Status: "COMPLETE", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	record := &RunArchiveRecord{TestID: "run-a", ArchivePath: "/archive/run-a", ManifestPath: "/archive/run-a/manifest.json", CreatedAt: now, CompletedAt: now}
	if err := store.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRunArchive(record); err != nil {
		t.Fatal(err)
	}
	items, err := store.ListPendingConfluencePublications(10)
	if err != nil || len(items) != 1 {
		t.Fatalf("queued: %v, %v", items, err)
	}
	claimed, ok, err := store.ClaimConfluencePublication("run-a", "project-a", c.ID, "automatic", true)
	if err != nil || !ok || claimed.Attempts != 1 {
		t.Fatalf("claim: %v, %v, %v", claimed, ok, err)
	}
	if _, ok, err := store.ClaimConfluencePublication("run-a", "project-a", c.ID, "automatic", true); err != nil || ok {
		t.Fatalf("double claim: %v, %v", ok, err)
	}
	for wantAttempt := 2; wantAttempt <= 3; wantAttempt++ {
		if err := store.FinishConfluencePublication("run-a", c.ID, "failed", "", "", "temporary error"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.Exec(`UPDATE confluence_publications SET updated_at=? WHERE test_id=?`, now.Add(-2*time.Minute), "run-a"); err != nil {
			t.Fatal(err)
		}
		retried, ok, err := store.ClaimConfluencePublication("run-a", "project-a", c.ID, "automatic", true)
		if err != nil || !ok || retried.Attempts != wantAttempt {
			t.Fatalf("retry %d: %v, %v, %v", wantAttempt, retried, ok, err)
		}
	}
	if err := store.FinishConfluencePublication("run-a", c.ID, "failed", "", "", "final error"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimConfluencePublication("run-a", "project-a", c.ID, "automatic", true); err != nil || ok {
		t.Fatalf("attempt limit: %v, %v", ok, err)
	}
	if err := store.FinishConfluencePublication("run-a", c.ID, "complete", "200", "https://example.atlassian.net/wiki/spaces/42/pages/200", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimConfluencePublication("run-a", "project-a", c.ID, "automatic", true); err != nil || ok {
		t.Fatalf("automatic republish: %v, %v", ok, err)
	}
	if _, ok, err := store.ClaimConfluencePublication("run-a", "project-a", c.ID, "manual", false); err != nil || !ok {
		t.Fatalf("manual update: %v, %v", ok, err)
	}
	if err := store.FinishConfluencePublication("run-a", c.ID, "complete", "", "", ""); err != nil {
		t.Fatal(err)
	}
	manual, err := store.GetConfluencePublication("run-a", c.ID)
	if err != nil || !manual.Automatic || manual.RequestedBy != "manual" {
		t.Fatalf("manual update lost automatic origin or actor: %v, %v", manual, err)
	}
	if deleted, err := store.DeleteConfluenceConnection(c.ID, c.ProjectID); err != nil || !deleted {
		t.Fatalf("delete: %v, %v", deleted, err)
	}
	if publication, err := store.GetConfluencePublication("run-a", c.ID); err != nil || publication.PageID != "200" {
		t.Fatalf("history after connection deletion: %v, %v", publication, err)
	}
	if err := store.DeleteProject("project-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetConfluencePublication("run-a", c.ID); err != sql.ErrNoRows {
		t.Fatalf("publication survived project deletion: %v", err)
	}
}

func TestConfluenceManualAttemptKeepsQueuedAutomaticRetry(t *testing.T) {
	store, err := NewSQLiteStore(t.TempDir() + "/confluence.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	if err := store.SaveProject(&Project{ID: "project-a", Name: "Project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTest(&TestRecord{ID: "run-a", ProjectID: "project-a", Name: "Run", Status: "COMPLETE", StartTime: now}); err != nil {
		t.Fatal(err)
	}
	c := &ConfluenceConnection{ID: "conn-a", ProjectID: "project-a", Name: "Wiki", Enabled: true, SiteURL: "https://example.atlassian.net", Email: "writer@example.com", SpaceID: "42", ParentPageID: "100", TokenSecretName: "wiki-token", AutoPublish: true}
	if err := store.CreateConfluenceConnection(c); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRunArchive(&RunArchiveRecord{TestID: "run-a", ArchivePath: "/archive/run-a", ManifestPath: "/archive/run-a/manifest.json", CreatedAt: now, CompletedAt: now}); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := store.ClaimConfluencePublication("run-a", "project-a", c.ID, "editor", false)
	if err != nil || !ok || !claimed.Automatic {
		t.Fatalf("manual claim lost automatic intent: %v, %v, %v", claimed, ok, err)
	}
	if err := store.FinishConfluencePublication("run-a", c.ID, "failed", "", "", "temporary error"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE confluence_publications SET updated_at=? WHERE test_id=?`, now.Add(-2*time.Minute), "run-a"); err != nil {
		t.Fatal(err)
	}
	pending, err := store.ListPendingConfluencePublications(10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("automatic retry missing after manual failure: %v, %v", pending, err)
	}
}

func testSelfSignedConfluenceCAPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "APEX Load Test Confluence CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestConfluenceDataCenterValidationAndRoundTrip(t *testing.T) {
	caPEM := testSelfSignedConfluenceCAPEM(t)
	dc := ConfluenceConnection{
		ID:              "dc-conn",
		ProjectID:       "project-a",
		Name:            "Azure Confluence 8.5.26",
		Enabled:         true,
		DeploymentType:  ConfluenceDeploymentDataCenter,
		SiteURL:         "https://wiki.azure.corp.internal/confluence/",
		AuthMode:        ConfluenceAuthBearerPAT,
		SpaceKey:        "PERF_2026",
		ParentPageID:    "987654",
		TokenSecretName: "confluence-pat-secret",
		CAPEM:           caPEM,
		ApprovedCIDRs:   []string{"10.20.1.50/24", "10.20.1.10/24"},
	}
	if err := dc.Validate(); err != nil {
		t.Fatalf("valid DC PAT connection rejected: %v", err)
	}
	if dc.SiteURL != "https://wiki.azure.corp.internal/confluence" {
		t.Fatalf("context path not preserved/trimmed: %q", dc.SiteURL)
	}
	if len(dc.ApprovedCIDRs) != 1 || dc.ApprovedCIDRs[0] != "10.20.1.0/24" {
		t.Fatalf("approved CIDRs not normalized/deduped: %#v", dc.ApprovedCIDRs)
	}
	if dc.TargetFingerprint == "" {
		t.Fatal("expected non-empty TargetFingerprint")
	}
	encoded, _ := json.Marshal(dc)
	for _, hidden := range []string{"confluence-pat-secret", "BEGIN CERTIFICATE"} {
		if strings.Contains(string(encoded), hidden) {
			t.Fatalf("sensitive field %q leaked in JSON: %s", hidden, encoded)
		}
	}

	// Data Center Basic Auth requires Username; Cloud email is not required.
	dcBasic := dc
	dcBasic.AuthMode = ConfluenceAuthBasic
	if err := dcBasic.Validate(); err == nil {
		t.Fatal("DC Basic Auth without username was accepted")
	}
	dcBasic.Username = "svc_apexload"
	if err := dcBasic.Validate(); err != nil {
		t.Fatalf("valid DC Basic connection rejected: %v", err)
	}

	// Reject dangerous paths, private keys in CA PEM, and IMDS/loopback CIDRs.
	badPath := dc
	badPath.SiteURL = "https://wiki.azure.corp.internal/confluence/../admin"
	if err := badPath.Validate(); err == nil {
		t.Fatal("path traversal URL accepted")
	}
	badCA := dc
	badCA.CAPEM = "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----"
	if err := badCA.Validate(); err == nil {
		t.Fatal("private key block in ca_pem accepted")
	}
	badCIDR := dc
	badCIDR.ApprovedCIDRs = []string{"169.254.169.254/32"}
	if err := badCIDR.Validate(); err == nil {
		t.Fatal("link-local IMDS CIDR accepted")
	}

	// Persist and round-trip via SQLiteStore + TargetFingerprint update on Cloud switch.
	store, err := NewSQLiteStore(t.TempDir() + "/confluence-dc.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	if err := store.SaveProject(&Project{ID: "project-a", Name: "Project", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateConfluenceConnection(&dc); err != nil {
		t.Fatalf("CreateConfluenceConnection: %v", err)
	}
	loaded, err := store.GetConfluenceConnection(dc.ID)
	if err != nil {
		t.Fatalf("GetConfluenceConnection: %v", err)
	}
	if loaded.DeploymentType != ConfluenceDeploymentDataCenter || loaded.AuthMode != ConfluenceAuthBearerPAT || loaded.SpaceKey != "PERF_2026" || loaded.CAPEM != strings.TrimSpace(caPEM) || len(loaded.ApprovedCIDRs) != 1 || loaded.ApprovedCIDRs[0] != "10.20.1.0/24" {
		t.Fatalf("loaded DC connection mismatch: %+v", loaded)
	}

	// Switch DC -> Cloud and confirm TargetFingerprint changes.
	oldFP := loaded.TargetFingerprint
	priorUpdated := loaded.UpdatedAt
	loaded.DeploymentType = ConfluenceDeploymentCloud
	loaded.AuthMode = ConfluenceAuthBasic
	loaded.SiteURL = "https://contoso.atlassian.net"
	loaded.Email = "perf@contoso.com"
	loaded.SpaceID = "42001"
	loaded.ParentPageID = "555001"
	loaded.CAPEM = ""
	loaded.ApprovedCIDRs = nil
	ok, err := store.UpdateConfluenceConnectionIfUnchanged(loaded, priorUpdated)
	if err != nil || !ok {
		t.Fatalf("UpdateConfluenceConnectionIfUnchanged: ok=%v err=%v", ok, err)
	}
	if loaded.TargetFingerprint == "" || loaded.TargetFingerprint == oldFP {
		t.Fatalf("expected changed TargetFingerprint on DC->Cloud switch: old=%q new=%q", oldFP, loaded.TargetFingerprint)
	}
	if loaded.SpaceKey != "" || loaded.Username != "" {
		t.Fatalf("expected unused DC fields cleared on Cloud validation: space_key=%q username=%q", loaded.SpaceKey, loaded.Username)
	}

	// Verify URL canonicalization (:443, case), CGNAT 100.64/10 acceptance, and public/wireserver CIDR rejections.
	canonTest := ConfluenceConnection{
		ID:              "dc-canon",
		ProjectID:       "project-a",
		Name:            "Canon DC",
		Enabled:         true,
		DeploymentType:  ConfluenceDeploymentDataCenter,
		SiteURL:         "https://WIKI.AZURE.CORP.INTERNAL:443/confluence/",
		AuthMode:        ConfluenceAuthBearerPAT,
		Username:        "stale-user",
		Email:           "stale@example.com",
		SpaceID:         "999",
		SpaceKey:        "PERF",
		ParentPageID:    "100",
		TokenSecretName: "dc-pat",
		ApprovedCIDRs:   []string{"100.64.12.5/24", "::ffff:10.30.1.5/120"},
	}
	if err := canonTest.Validate(); err != nil {
		t.Fatalf("valid CGNAT + :443 DC connection rejected: %v", err)
	}
	if canonTest.SiteURL != "https://wiki.azure.corp.internal/confluence" {
		t.Fatalf("expected canonical SiteURL without :443, got %q", canonTest.SiteURL)
	}
	if canonTest.Username != "" || canonTest.Email != "" || canonTest.SpaceID != "" {
		t.Fatalf("expected unused cross-mode fields cleared: %+v", canonTest)
	}
	if len(canonTest.ApprovedCIDRs) != 2 || canonTest.ApprovedCIDRs[0] != "10.30.1.0/24" || canonTest.ApprovedCIDRs[1] != "100.64.12.0/24" {
		t.Fatalf("unexpected normalized CIDRs: %#v", canonTest.ApprovedCIDRs)
	}
	for _, disallowed := range []string{"128.0.0.0/1", "168.63.129.16/32", "169.254.0.0/16", "127.0.0.0/8", "fd00:ec2::254/128"} {
		bad := canonTest
		bad.ApprovedCIDRs = []string{disallowed}
		if err := bad.Validate(); err == nil {
			t.Fatalf("disallowed CIDR %q was accepted", disallowed)
		}
	}

	// IPv6 literal with :443 retains brackets; traversal/matrix/; and trailing '?' are rejected; Cloud clears CAPEM/ApprovedCIDRs.
	ipv6Canon, err := CanonicalConfluenceSiteURL(ConfluenceDeploymentDataCenter, "https://[FD00::10]:443/confluence/")
	if err != nil || ipv6Canon != "https://[fd00::10]/confluence" {
		t.Fatalf("IPv6 canonicalization failed: got %q, err=%v", ipv6Canon, err)
	}
	for _, badURL := range []string{
		"https://wiki.azure.corp.internal/confluence?",
		"https://wiki.azure.corp.internal/confluence/..;/manager",
		"https://wiki.azure.corp.internal/confluence/%2e%2e/other",
		"https://wiki.azure.corp.internal/confluence\\admin",
	} {
		if _, err := CanonicalConfluenceSiteURL(ConfluenceDeploymentDataCenter, badURL); err == nil {
			t.Fatalf("expected CanonicalConfluenceSiteURL to reject %q", badURL)
		}
	}
	cloudCleanup := ConfluenceConnection{
		ID: "cloud-clean", ProjectID: "project-a", Name: "Cloud", Enabled: false,
		DeploymentType: ConfluenceDeploymentCloud, SiteURL: "https://example.atlassian.net/wiki",
		AuthMode: ConfluenceAuthBasic, CAPEM: caPEM, ApprovedCIDRs: []string{"10.20.0.0/16"},
	}
	if err := cloudCleanup.Validate(); err != nil {
		t.Fatalf("Validate Cloud cleanup: %v", err)
	}
	if cloudCleanup.CAPEM != "" || len(cloudCleanup.ApprovedCIDRs) != 0 {
		t.Fatalf("expected Cloud validation to clear CAPEM and ApprovedCIDRs: %+v", cloudCleanup)
	}

	// Lowercase global space keys uppercase cleanly while personal (~) spaces preserve case.
	globalLower := ConfluenceConnection{
		ID: "dc-lower-space", ProjectID: "project-a", Name: "Lower Space", Enabled: false,
		DeploymentType: ConfluenceDeploymentDataCenter, SiteURL: "https://wiki.azure.corp.internal/confluence",
		AuthMode: ConfluenceAuthBearerPAT, SpaceKey: " perf ", ParentPageID: "100",
	}
	if err := globalLower.Validate(); err != nil {
		t.Fatalf("Validate lowercase global space: %v", err)
	}
	if globalLower.SpaceKey != "PERF" {
		t.Fatalf("expected uppercase global SpaceKey PERF, got %q", globalLower.SpaceKey)
	}
	globalUpper := globalLower
	globalUpper.SpaceKey = "PERF"
	if globalLower.ComputeTargetFingerprint() != globalUpper.ComputeTargetFingerprint() {
		t.Fatalf("expected identical fingerprint for canonicalized space keys")
	}

	personalSpace := globalLower
	personalSpace.ID = "dc-personal-space"
	personalSpace.SpaceKey = " ~jSmith "
	if err := personalSpace.Validate(); err != nil {
		t.Fatalf("Validate personal space: %v", err)
	}
	if personalSpace.SpaceKey != "~jSmith" {
		t.Fatalf("expected personal space ~jSmith to preserve case, got %q", personalSpace.SpaceKey)
	}
	if _, err := CanonicalConfluenceSiteURL(ConfluenceDeploymentDataCenter, "https://wiki.azure.corp.internal:0443/confluence"); err == nil {
		t.Fatal("expected CanonicalConfluenceSiteURL to reject leading-zero port :0443")
	}

	// Enterprise personal spaces (~first.last, ~user@domain.com) are accepted while .. traversal is rejected.
	for _, validKey := range []string{"~first.last", "~john.smith@contoso.com"} {
		ps := globalLower
		ps.ID = "dc-ps-" + validKey
		ps.SpaceKey = validKey
		if err := ps.Validate(); err != nil {
			t.Fatalf("expected valid personal space %q to pass validation: %v", validKey, err)
		}
	}
	badPersonal := globalLower
	badPersonal.SpaceKey = "~john..smith"
	if err := badPersonal.Validate(); err == nil {
		t.Fatal("expected personal space with '..' traversal to be rejected")
	}
}
