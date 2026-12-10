package kubeops

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClientDeletePod(t *testing.T) {
	client, cleanup := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r, "token-a")
		if r.Method != http.MethodDelete {
			t.Fatalf("method = %s, want DELETE", r.Method)
		}
		if r.URL.Path != "/api/v1/namespaces/apex/pods/apexload-generator-0" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer cleanup()

	if err := client.DeletePod(context.Background(), "apex", "apexload-generator-0"); err != nil {
		t.Fatalf("DeletePod() error = %v", err)
	}
}

func TestClientRolloutRestartPatchesWorkloadTemplateAnnotation(t *testing.T) {
	tests := []struct {
		name     string
		kind     string
		wantPath string
	}{
		{
			name:     "deployment",
			kind:     "deployment",
			wantPath: "/apis/apps/v1/namespaces/apex/deployments/apexload-controller",
		},
		{
			name:     "statefulset",
			kind:     "statefulset",
			wantPath: "/apis/apps/v1/namespaces/apex/statefulsets/apexload-generator",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, cleanup := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requireBearer(t, r, "token-a")
				if r.Method != http.MethodPatch {
					t.Fatalf("method = %s, want PATCH", r.Method)
				}
				if r.URL.Path != tc.wantPath {
					t.Fatalf("path = %q, want %q", r.URL.Path, tc.wantPath)
				}
				if got := r.Header.Get("Content-Type"); !strings.Contains(got, "application/strategic-merge-patch+json") {
					t.Fatalf("Content-Type = %q", got)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatalf("decode patch body: %v", err)
				}
				restartedAt := nestedString(body, "spec", "template", "metadata", "annotations", "kubectl.kubernetes.io/restartedAt")
				if restartedAt == "" {
					t.Fatalf("patch body missing restartedAt annotation: %#v", body)
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer cleanup()

			if err := client.RolloutRestart(context.Background(), tc.kind, "apex", strings.TrimPrefix(tc.wantPath[strings.LastIndex(tc.wantPath, "/"):], "/")); err != nil {
				t.Fatalf("RolloutRestart() error = %v", err)
			}
		})
	}
}

func TestClientPatchPodAnnotations(t *testing.T) {
	var seenPatches []map[string]any
	client, cleanup := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r, "token-a")
		if r.Method != http.MethodPatch {
			t.Fatalf("method = %s, want PATCH", r.Method)
		}
		if want := "/api/v1/namespaces/apex/pods/apexload-controller-abc"; r.URL.Path != want {
			t.Fatalf("path = %q, want %q", r.URL.Path, want)
		}
		if got := r.Header.Get("Content-Type"); !strings.Contains(got, "application/merge-patch+json") {
			t.Fatalf("Content-Type = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode patch body: %v", err)
		}
		seenPatches = append(seenPatches, body)
		w.WriteHeader(http.StatusOK)
	}))
	defer cleanup()

	cost := "-2147483647"
	if err := client.PatchPodAnnotations(context.Background(), "apex", "apexload-controller-abc", map[string]*string{
		"controller.kubernetes.io/pod-deletion-cost": &cost,
	}); err != nil {
		t.Fatalf("PatchPodAnnotations(set) error = %v", err)
	}
	if err := client.PatchPodAnnotations(context.Background(), "apex", "apexload-controller-abc", map[string]*string{
		"controller.kubernetes.io/pod-deletion-cost": nil,
	}); err != nil {
		t.Fatalf("PatchPodAnnotations(clear) error = %v", err)
	}
	if len(seenPatches) != 2 {
		t.Fatalf("seenPatches = %d, want 2", len(seenPatches))
	}
	if got := nestedString(seenPatches[0], "metadata", "annotations", "controller.kubernetes.io/pod-deletion-cost"); got != "-2147483647" {
		t.Fatalf("first patch annotation = %q, want -2147483647", got)
	}
	meta := seenPatches[1]["metadata"].(map[string]any)
	ann := meta["annotations"].(map[string]any)
	if val, exists := ann["controller.kubernetes.io/pod-deletion-cost"]; !exists || val != nil {
		t.Fatalf("second patch expected explicit null to clear annotation, got exists=%v val=%v", exists, val)
	}
}

func TestClientScaleStatefulSetPatchesReplicas(t *testing.T) {
	client, cleanup := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r, "token-a")
		if r.Method != http.MethodPatch {
			t.Fatalf("method = %s, want PATCH", r.Method)
		}
		if want := "/apis/apps/v1/namespaces/apex/statefulsets/apexload-generator"; r.URL.Path != want {
			t.Fatalf("path = %q, want %q", r.URL.Path, want)
		}
		if got := r.Header.Get("Content-Type"); !strings.Contains(got, "application/merge-patch+json") {
			t.Fatalf("Content-Type = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode patch body: %v", err)
		}
		spec, _ := body["spec"].(map[string]any)
		if spec == nil || spec["replicas"] != float64(7) {
			t.Fatalf("patch body = %#v, want spec.replicas=7", body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer cleanup()

	if err := client.ScaleStatefulSet(context.Background(), "apex", "apexload-generator", 7); err != nil {
		t.Fatalf("ScaleStatefulSet() error = %v", err)
	}
	if err := client.ScaleStatefulSet(context.Background(), "apex", "apexload-generator", -1); err == nil {
		t.Fatal("ScaleStatefulSet() with negative replicas should error")
	}
}

func TestClientPodByIP(t *testing.T) {
	tests := []struct {
		name    string
		pods    []map[string]any
		want    string
		wantErr error
	}{
		{
			name: "match",
			pods: []map[string]any{
				podItem("apexload-generator-0", "10.0.0.10"),
				podItem("apexload-generator-1", "10.0.0.11"),
			},
			want: "apexload-generator-1",
		},
		{
			name: "no match",
			pods: []map[string]any{
				podItem("apexload-generator-0", "10.0.0.10"),
			},
			wantErr: ErrPodNotFound,
		},
		{
			name: "multiple matches",
			pods: []map[string]any{
				podItem("apexload-generator-0", "10.0.0.11"),
				podItem("apexload-generator-1", "10.0.0.11"),
			},
			wantErr: ErrPodMultipleMatches,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client, cleanup := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requireBearer(t, r, "token-a")
				if r.Method != http.MethodGet {
					t.Fatalf("method = %s, want GET", r.Method)
				}
				if r.URL.Path != "/api/v1/namespaces/apex/pods" {
					t.Fatalf("path = %q", r.URL.Path)
				}
				if got := r.URL.Query().Get("labelSelector"); got != "app=generator" {
					t.Fatalf("labelSelector = %q", got)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"items": tc.pods})
			}))
			defer cleanup()

			got, err := client.PodByIP(context.Background(), "apex", "app=generator", "10.0.0.11")
			if tc.wantErr != nil {
				if err != tc.wantErr {
					t.Fatalf("PodByIP() error = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("PodByIP() error = %v", err)
			}
			if got.Name != tc.want {
				t.Fatalf("PodByIP().Name = %q, want %q", got.Name, tc.want)
			}
		})
	}
}

func TestClientListPodsIncludesTerminationAndReadiness(t *testing.T) {
	client, cleanup := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r, "token-a")
		if r.URL.Path != "/api/v1/namespaces/apex/pods" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				podItem("apexload-generator-0", "10.0.0.10"),
				terminatingPodItem("apexload-generator-1", "10.0.0.11"),
			},
		})
	}))
	defer cleanup()

	pods, err := client.ListPods(context.Background(), "apex", "app=generator")
	if err != nil {
		t.Fatalf("ListPods() error = %v", err)
	}
	if len(pods) != 2 {
		t.Fatalf("ListPods() returned %d pods, want 2", len(pods))
	}
	if !pods[0].Ready || pods[0].Terminating {
		t.Fatalf("first pod readiness/termination = ready %v terminating %v, want ready true terminating false", pods[0].Ready, pods[0].Terminating)
	}
	if pods[1].Ready || !pods[1].Terminating {
		t.Fatalf("second pod readiness/termination = ready %v terminating %v, want ready false terminating true", pods[1].Ready, pods[1].Terminating)
	}
}

func TestClientRereadsTokenAndRetriesAfterAuthFailure(t *testing.T) {
	dir := t.TempDir()
	tokenFile := dir + "/token"
	if err := os.WriteFile(tokenFile, []byte("expired\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}

	var attempts atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch attempts.Add(1) {
		case 1:
			requireBearer(t, r, "expired")
			if err := os.WriteFile(tokenFile, []byte("fresh\n"), 0o600); err != nil {
				t.Fatalf("rotate token: %v", err)
			}
			http.Error(w, "expired", http.StatusUnauthorized)
		case 2:
			requireBearer(t, r, "fresh")
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		default:
			t.Fatalf("unexpected attempt %d", attempts.Load())
		}
	}))
	defer server.Close()

	caFile := writeServerCA(t, dir, server)
	client, err := NewInClusterClient(Config{
		Namespace:    "apex",
		APIServerURL: server.URL,
		TokenFile:    tokenFile,
		CAFile:       caFile,
	})
	if err != nil {
		t.Fatalf("NewInClusterClient() error = %v", err)
	}

	if _, err := client.ListPods(context.Background(), "apex", "app=generator"); err != nil {
		t.Fatalf("ListPods() error = %v", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2", attempts.Load())
	}
}

func TestClientReportsInvalidCA(t *testing.T) {
	dir := t.TempDir()
	tokenFile := dir + "/token"
	caFile := dir + "/ca.crt"
	if err := os.WriteFile(tokenFile, []byte("token-a\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	if err := os.WriteFile(caFile, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	client, err := NewInClusterClient(Config{
		Namespace:    "apex",
		APIServerURL: "https://127.0.0.1:65535",
		TokenFile:    tokenFile,
		CAFile:       caFile,
	})
	if err != nil {
		t.Fatalf("NewInClusterClient() error = %v", err)
	}

	_, err = client.ListPods(context.Background(), "apex", "app=generator")
	if err == nil || !strings.Contains(err.Error(), "PEM certificate") {
		t.Fatalf("ListPods() error = %v, want PEM certificate error", err)
	}
}

func TestClientRejectsOversizedAPIResponse(t *testing.T) {
	client, cleanup := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), int(maxKubernetesAPIResponseBytes+1)))
	}))
	defer cleanup()

	_, err := client.ListPods(context.Background(), "apex", "app=generator")
	if err == nil || !strings.Contains(err.Error(), "response exceeds") {
		t.Fatalf("ListPods oversized response error = %v", err)
	}
}

func TestClientRejectsOversizedCredentialFiles(t *testing.T) {
	dir := t.TempDir()
	tokenFile := dir + "/token"
	if err := os.WriteFile(tokenFile, bytes.Repeat([]byte("t"), int(maxServiceAccountTokenBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := NewInClusterClient(Config{Namespace: "apex", APIServerURL: "https://127.0.0.1", TokenFile: tokenFile})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.cfg.TokenSource.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "file exceeds") {
		t.Fatalf("token source oversized error = %v", err)
	}

	caFile := dir + "/ca.crt"
	if err := os.WriteFile(caFile, bytes.Repeat([]byte("c"), int(maxServiceAccountCABytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := buildHTTPClient(Config{CAFile: caFile}); err == nil || !strings.Contains(err.Error(), "file exceeds") {
		t.Fatalf("buildHTTPClient oversized CA error = %v", err)
	}
}

func TestClientCachesHTTPClientAcrossCalls(t *testing.T) {
	dir := t.TempDir()
	tokenFile := dir + "/token"
	if err := os.WriteFile(tokenFile, []byte("token-a\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
	}))
	defer server.Close()

	caFile := writeServerCA(t, dir, server)
	client, err := NewInClusterClient(Config{
		Namespace:    "apex",
		APIServerURL: server.URL,
		TokenFile:    tokenFile,
		CAFile:       caFile,
	})
	if err != nil {
		t.Fatalf("NewInClusterClient() error = %v", err)
	}

	if _, err := client.ListPods(context.Background(), "apex", "app=generator"); err != nil {
		t.Fatalf("first ListPods() error = %v", err)
	}
	// Corrupt the CA on disk. A client rebuilt per call would re-read it and fail;
	// a cached client keeps working.
	if err := os.WriteFile(caFile, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("corrupt CA: %v", err)
	}
	if _, err := client.ListPods(context.Background(), "apex", "app=generator"); err != nil {
		t.Fatalf("second ListPods() after CA corruption error = %v; client was not cached", err)
	}
}

func newTestClient(t *testing.T, handler http.Handler) (*Client, func()) {
	t.Helper()
	dir := t.TempDir()
	tokenFile := dir + "/token"
	if err := os.WriteFile(tokenFile, []byte("token-a\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}
	server := httptest.NewTLSServer(handler)
	caFile := writeServerCA(t, dir, server)
	client, err := NewInClusterClient(Config{
		Namespace:         "apex",
		GeneratorSelector: "app=generator",
		APIServerURL:      server.URL,
		TokenFile:         tokenFile,
		CAFile:            caFile,
	})
	if err != nil {
		server.Close()
		t.Fatalf("NewInClusterClient() error = %v", err)
	}
	return client, server.Close
}

func writeServerCA(t *testing.T, dir string, server *httptest.Server) string {
	t.Helper()
	cert := server.Certificate()
	if _, err := x509.ParseCertificate(cert.Raw); err != nil {
		t.Fatalf("parse server certificate: %v", err)
	}
	caFile := dir + "/ca.crt"
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	if err := os.WriteFile(caFile, pemBytes, 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	return caFile
}

func requireBearer(t *testing.T, r *http.Request, token string) {
	t.Helper()
	if got := r.Header.Get("Authorization"); got != "Bearer "+token {
		t.Fatalf("Authorization = %q, want Bearer %s", got, token)
	}
}

func podItem(name string, ip string) map[string]any {
	return map[string]any{
		"metadata": map[string]any{
			"name":      name,
			"namespace": "apex",
		},
		"status": map[string]any{
			"podIP": ip,
			"phase": "Running",
			"conditions": []map[string]any{
				{"type": "Ready", "status": "True"},
			},
		},
	}
}

func terminatingPodItem(name string, ip string) map[string]any {
	item := podItem(name, ip)
	metadata := item["metadata"].(map[string]any)
	metadata["deletionTimestamp"] = "2026-06-26T17:30:00Z"
	status := item["status"].(map[string]any)
	status["conditions"] = []map[string]any{
		{"type": "Ready", "status": "False"},
	}
	return item
}

func nestedString(value map[string]any, keys ...string) string {
	var current any = value
	for _, key := range keys {
		m, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = m[key]
	}
	out, _ := current.(string)
	return out
}

func TestClientListPodsPreservesImmutableUIDAndNode(t *testing.T) {
	client, cleanup := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r, "token-a")
		_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"gen-0","namespace":"apex","uid":"pod-uid"},"spec":{"nodeName":"worker-2"},"status":{"podIP":"10.0.0.1","phase":"Running","conditions":[{"type":"Ready","status":"True"}]}},{"metadata":{"name":"unscheduled"},"status":{"phase":"Pending"}}]}`))
	}))
	defer cleanup()
	pods, err := client.ListPods(context.Background(), "apex", "app=generator")
	if err != nil {
		t.Fatal(err)
	}
	if len(pods) != 2 || pods[0].UID != "pod-uid" || pods[0].NodeName != "worker-2" || pods[0].Namespace != "apex" || !pods[0].Ready {
		t.Fatalf("lost pod placement: %+v", pods)
	}
	if pods[1].UID != "" || pods[1].NodeName != "" || pods[1].Namespace != "apex" {
		t.Fatalf("fabricated missing placement: %+v", pods[1])
	}
}

func TestClientListPodsExtractsReplicaSetOwnerAndAnnotations(t *testing.T) {
	client, cleanup := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r, "token-a")
		_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"ctrl-a","namespace":"apex","uid":"u1","annotations":{"controller.kubernetes.io/pod-deletion-cost":"-2147483647"},"ownerReferences":[{"apiVersion":"apps/v1","kind":"ReplicaSet","name":"ctrl-rs-1","uid":"rs-uid-1","controller":true}]},"status":{"podIP":"10.0.0.5","phase":"Running","conditions":[{"type":"Ready","status":"True"}]}}]}`))
	}))
	defer cleanup()
	pods, err := client.ListPods(context.Background(), "apex", "app=controller")
	if err != nil {
		t.Fatal(err)
	}
	if len(pods) != 1 {
		t.Fatalf("pods=%d, want 1", len(pods))
	}
	if pods[0].OwnerReplicaSetUID != "rs-uid-1" || pods[0].OwnerReplicaSetName != "ctrl-rs-1" {
		t.Fatalf("ReplicaSet owner mismatch: %+v", pods[0])
	}
	if got := pods[0].Annotations["controller.kubernetes.io/pod-deletion-cost"]; got != "-2147483647" {
		t.Fatalf("annotations = %#v, want pod-deletion-cost", pods[0].Annotations)
	}
}

func TestClientPatchPodAnnotationsVerifiesReadback(t *testing.T) {
	client, cleanup := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireBearer(t, r, "token-a")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"metadata":{"name":"apexload-controller-abc","annotations":{}}}`))
	}))
	defer cleanup()
	cost := "-2147483647"
	err := client.PatchPodAnnotations(context.Background(), "apex", "apexload-controller-abc", map[string]*string{
		"controller.kubernetes.io/pod-deletion-cost": &cost,
	})
	if err == nil || !strings.Contains(err.Error(), "readback") {
		t.Fatalf("expected annotation readback mismatch error, got %v", err)
	}
}
