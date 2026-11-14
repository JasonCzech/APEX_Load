package generatorrpc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	pb "github.com/jasonczech/apexload/api/proto"
	"github.com/jasonczech/apexload/pkg/dsl"
	"google.golang.org/grpc"
)

type redactionDropAckRPC struct {
	pb.GeneratorControlClient
	groups []string
}

func (r *redactionDropAckRPC) AssignWork(context.Context, *pb.WorkAssignment, ...grpc.CallOption) (*pb.AssignmentAck, error) {
	return &pb.AssignmentAck{Accepted: true, ScriptSourcedRedactionDroppedGroups: r.groups}, nil
}

func TestAssignmentResultReportsRedactionDropOnlyForTheAssignedGroup(t *testing.T) {
	client := &Client{rpc: &redactionDropAckRPC{groups: []string{"checkout", "other"}}, connection: &sharedClientConnection{}}
	dropped, err := client.AssignWork(context.Background(), Assignment{TestID: "run", GroupName: "checkout"})
	if err != nil || !dropped.ScriptSourcedRedactionDropped {
		t.Fatalf("assigned group's drop = %+v, %v", dropped, err)
	}
	unrelated, err := client.AssignWork(context.Background(), Assignment{TestID: "run", GroupName: "browse"})
	if err != nil || unrelated.ScriptSourcedRedactionDropped {
		t.Fatalf("a drop named for another group was attributed: %+v, %v", unrelated, err)
	}
}

func TestStagedGroupReportsRedactionDropInAckAndArchive(t *testing.T) {
	t.Setenv("APEXLOAD_ARCHIVE_DIR", t.TempDir())
	service := NewService("redaction-drop", 10, WithExecution(), WithAssignmentStageTTL(time.Minute))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = service.Shutdown(ctx)
	})
	stagedScript := func(redact bool) []byte {
		payload, err := json.Marshal(&dsl.Script{
			Name:     "oversized",
			Protocol: "http",
			Config:   dsl.ScriptConfig{BaseURL: "http://127.0.0.1", Log: dsl.LogConfig{RedactRunEvidence: &redact}},
			Metadata: &dsl.ScriptMetadata{Import: &dsl.ImportMetadata{
				Source:    "fixture",
				Preserved: map[string]any{dsl.ImportPreservedCredentialPolicyKey: dsl.ImportPreservedCredentialPolicyPreserve},
			}},
			Actions: []dsl.Action{{
				Name: "verify", Type: "POST", Method: "POST", Target: "/verify",
				HeaderList: dsl.HeaderList{{Name: "Content-Type", Value: "application/json"}},
				// Larger than the generator's redaction matcher bound.
				Body: `{"pin":"` + strings.Repeat("q", (16<<20)+1) + `"}`,
				Metadata: map[string]any{dsl.ImportPreservedCredentialTargetsMetadataKey: []any{
					map[string]any{"field": "body", "pointer": "/pin"},
				}},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return payload
	}
	ack, err := service.AssignWork(context.Background(), &pb.WorkAssignment{
		TestId: "redaction-drop-run", GroupName: "checkout", ScriptId: "script", ScriptContent: stagedScript(true), TargetDurationSeconds: 60,
	})
	if err != nil || !ack.GetAccepted() {
		t.Fatalf("stage = (%#v, %v)", ack, err)
	}
	if got := ack.GetScriptSourcedRedactionDroppedGroups(); len(got) != 1 || got[0] != "checkout" {
		t.Fatalf("ack dropped groups = %q, want the staged group", got)
	}
	writer := service.archiveManager.writer("redaction-drop-run")
	if writer == nil {
		t.Fatal("staged run has no archive writer")
	}
	writer.mu.Lock()
	recorded := append([]string(nil), writer.manifest.ScriptSourcedRedactionDroppedGroups...)
	writer.mu.Unlock()
	if len(recorded) != 1 || recorded[0] != "checkout" {
		t.Fatalf("archive manifest dropped groups = %q", recorded)
	}

	quiet, err := service.AssignWork(context.Background(), &pb.WorkAssignment{
		TestId: "redaction-kept-run", GroupName: "checkout", ScriptId: "script-off", ScriptContent: stagedScript(false), TargetDurationSeconds: 60,
	})
	if err != nil || !quiet.GetAccepted() || len(quiet.GetScriptSourcedRedactionDroppedGroups()) != 0 {
		t.Fatalf("setting off = (%#v, %v), want no drop", quiet, err)
	}
}

func TestArchiveManifestRecordsEachRedactionDroppedGroupOnce(t *testing.T) {
	recorder := &archiveRecorder{}
	recorder.recordScriptSourcedRedactionDropped("checkout")
	recorder.recordScriptSourcedRedactionDropped("browse")
	recorder.recordScriptSourcedRedactionDropped("checkout")
	recorder.recordScriptSourcedRedactionDropped(" ")
	encoded, err := json.Marshal(recorder.manifest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"script_sourced_redaction_dropped_groups":["browse","checkout"]`) {
		t.Fatalf("manifest = %s", encoded)
	}
}
