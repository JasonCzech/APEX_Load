package storage

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSaveRunArchiveWithoutAutoPublishSkipsConfluence(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "archive-nopublish.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	requireProjectFixtures(t, store, "proj-import", "proj-live")
	for _, proj := range []string{"proj-import", "proj-live"} {
		if err := store.CreateConfluenceConnection(&ConfluenceConnection{
			ID:              "conf-" + proj,
			ProjectID:       proj,
			Name:            "Confluence",
			SiteURL:         "https://example.atlassian.net",
			Email:           "bot@example.com",
			SpaceID:         "12345",
			ParentPageID:    "67890",
			TokenSecretName: "confluence-token",
			Enabled:         true,
			AutoPublish:     true,
		}); err != nil {
			t.Fatalf("CreateConfluenceConnection(%s): %v", proj, err)
		}
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, tc := range []struct {
		testID      string
		projectID   string
		autoPublish bool
	}{
		{testID: "run-imported", projectID: "proj-import", autoPublish: false},
		{testID: "run-live", projectID: "proj-live", autoPublish: true},
	} {
		if err := store.SaveTest(&TestRecord{
			ID:        tc.testID,
			ProjectID: tc.projectID,
			Name:      tc.testID,
			Status:    "COMPLETE",
			StartTime: now,
			EndTime:   &now,
		}); err != nil {
			t.Fatalf("SaveTest(%s): %v", tc.testID, err)
		}
		record := &RunArchiveRecord{
			TestID:         tc.testID,
			SchemaVersion:  archiveRecordSchemaVersion,
			ArchiveBackend: "filesystem",
			ArchivePath:    "/tmp/" + tc.testID,
			ManifestPath:   "/tmp/" + tc.testID + "/manifest.json",
			ManifestSHA256: strings.Repeat("a", 64),
			CreatedAt:      now,
			CompletedAt:    now,
		}
		if tc.autoPublish {
			err = store.SaveRunArchive(record)
		} else {
			err = store.SaveRunArchiveWithoutAutoPublish(record)
		}
		if err != nil {
			t.Fatalf("save archive(%s): %v", tc.testID, err)
		}
	}

	pubsImport, err := store.ListConfluencePublications("run-imported")
	if err != nil {
		t.Fatal(err)
	}
	if len(pubsImport) != 0 {
		t.Fatalf("imported archive unexpectedly enqueued %d Confluence publications", len(pubsImport))
	}
	pubsLive, err := store.ListConfluencePublications("run-live")
	if err != nil {
		t.Fatal(err)
	}
	if len(pubsLive) != 1 {
		t.Fatalf("live archive expected 1 Confluence publication, got %d", len(pubsLive))
	}
}

func TestRunDatasetCompanionStoreRoundTrip(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "companion.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	requireProjectFixtures(t, store, "proj-target")
	now := time.Date(2026, 11, 20, 14, 30, 0, 0, time.UTC)
	if err := store.SaveTest(&TestRecord{
		ID:        "imported-run",
		ProjectID: "proj-target",
		Name:      "Imported Peak Run",
		Status:    "COMPLETE",
		StartTime: now,
		EndTime:   &now,
	}); err != nil {
		t.Fatal(err)
	}

	// Empty state returns nil / empty without error.
	if eval, err := store.GetThresholdEvaluation("imported-run"); err != nil || eval != nil {
		t.Fatalf("GetThresholdEvaluation empty = (%+v, %v), want (nil, nil)", eval, err)
	}
	if incs, err := store.ListThresholdIncidentsForTest("proj-target", "imported-run"); err != nil || len(incs) != 0 {
		t.Fatalf("ListThresholdIncidentsForTest empty = (%+v, %v)", incs, err)
	}

	// Threshold evaluation & incidents restore (always stored inactive on terminal imported run).
	ackAt := now.Add(2 * time.Minute)
	evalIn := &ThresholdEvaluationRecord{
		TestID:      "source-run",
		ProjectID:   "source-proj",
		EvaluatedAt: now.Add(time.Minute),
		Covered:     true,
	}
	incidentsIn := []ThresholdIncident{
		{
			ID:             "source-inc-1",
			ProjectID:      "source-proj",
			TestID:         "source-run",
			TestName:       "Source Run",
			Key:            "p95_latency",
			Severity:       "danger",
			Payload:        map[string]any{"observed": 812.5, "threshold": 500},
			Active:         true,
			FirstSeenAt:    now.Add(10 * time.Second),
			LastSeenAt:     now.Add(45 * time.Second),
			AcknowledgedBy: "alice",
			AcknowledgedAt: &ackAt,
		},
	}
	if err := store.RestoreThresholdEvaluationAndIncidents("proj-target", "imported-run", "Imported Peak Run", evalIn, incidentsIn); err != nil {
		t.Fatalf("RestoreThresholdEvaluationAndIncidents: %v", err)
	}
	evalOut, err := store.GetThresholdEvaluation("imported-run")
	if err != nil || evalOut == nil || !evalOut.Covered || !evalOut.EvaluatedAt.Equal(evalIn.EvaluatedAt) {
		t.Fatalf("GetThresholdEvaluation = (%+v, %v)", evalOut, err)
	}
	incsOut, err := store.ListThresholdIncidentsForTest("proj-target", "imported-run")
	if err != nil || len(incsOut) != 1 {
		t.Fatalf("ListThresholdIncidentsForTest = (%+v, %v)", incsOut, err)
	}
	if incsOut[0].ID == "source-inc-1" || incsOut[0].Active || incsOut[0].Severity != "danger" || incsOut[0].AcknowledgedBy != "alice" || incsOut[0].ResolvedAt == nil {
		t.Fatalf("unexpected restored incident: %+v", incsOut[0])
	}

	// Completed RCA analysis + critiques restore with fresh IDs and revision.
	digest := strings.Repeat("c", 64)
	analysisIn := &RCAAnalysis{
		ID:          "source-rca-1",
		ProjectID:   "proj-target",
		TestID:      "imported-run",
		Revision:    7,
		State:       RCAStateCompleted,
		CreatedAt:   now.Add(2 * time.Minute),
		CompletedAt: &ackAt,
		InputDigest: digest,
		Origin:      RCAOriginRequested,
		Payload:     json.RawMessage(`{"assessment":{"run_id":"imported-run","hypotheses":[]}}`),
	}
	critiquesIn := []RCACritique{
		{
			ID:        "source-critique-1",
			CreatedAt: now.Add(3 * time.Minute),
			CreatedBy: "bob",
			Payload:   json.RawMessage(`{"summary":"Looks accurate"}`),
		},
	}
	if err := store.ImportCompletedRCAAnalysis(analysisIn, critiquesIn); err != nil {
		t.Fatalf("ImportCompletedRCAAnalysis: %v", err)
	}
	if analysisIn.ID == "source-rca-1" || analysisIn.Revision != 1 {
		t.Fatalf("expected fresh ID and revision 1, got id=%q rev=%d", analysisIn.ID, analysisIn.Revision)
	}
	latest, err := store.LatestCompletedRCAAnalysis("proj-target", "imported-run")
	if err != nil || latest == nil || latest.ID != analysisIn.ID {
		t.Fatalf("LatestCompletedRCAAnalysis = (%+v, %v)", latest, err)
	}
	critiquesOut, err := store.ListRCACritiques("proj-target", "imported-run", latest.ID)
	if err != nil || len(critiquesOut) != 1 || critiquesOut[0].CreatedBy != "bob" {
		t.Fatalf("ListRCACritiques = (%+v, %v)", critiquesOut, err)
	}

	// Telemetry policy segments restore.
	segmentsIn := []TelemetryPolicySegment{
		{
			TestID:                 "source-run",
			Sequence:               2,
			EffectiveAt:            now.Add(15 * time.Second),
			Receipt:                json.RawMessage(`{"policy_id":"pol-1"}`),
			Source:                 "run_selection",
			PolicyID:               "pol-1",
			RequestID:              "req-1",
			RequestedBySubject:     "alice",
			RequestedByDisplayName: "Alice",
			CreatedAt:              now.Add(15 * time.Second),
		},
		{
			TestID:      "source-run",
			Sequence:    3,
			EffectiveAt: now.Add(30 * time.Second),
			Receipt:     json.RawMessage(`{"policy_id":"pol-2"}`),
			Source:      "system_settings",
			RequestID:   "req-1", // duplicate request_id normalized safely
			CreatedAt:   now.Add(30 * time.Second),
		},
	}
	if err := store.RestoreTelemetryPolicySegments("imported-run", segmentsIn); err != nil {
		t.Fatalf("RestoreTelemetryPolicySegments: %v", err)
	}
	segmentsOut, err := store.ListTelemetryPolicySegments("imported-run")
	if err != nil || len(segmentsOut) != 2 {
		t.Fatalf("ListTelemetryPolicySegments = (%+v, %v)", segmentsOut, err)
	}
	if segmentsOut[0].Sequence != 2 || segmentsOut[1].Sequence != 3 {
		t.Fatalf("unexpected segment sequences: %+v", segmentsOut)
	}
	if segmentsOut[0].PolicyID != "" || segmentsOut[0].RequestedBySubject != "" || segmentsOut[0].RequestedByDisplayName != "" {
		t.Fatalf("expected foreign policy_id and requester fields cleared on restored segment, got %+v", segmentsOut[0])
	}
}
