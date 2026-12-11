package main

import (
	"errors"
	"strings"
	"testing"
)

func TestRequireControllerAutoscalingPodClient(t *testing.T) {
	if err := requireControllerAutoscalingPodClient(false, "", errors.New("not in cluster")); err != nil {
		t.Fatalf("autoscaling off must not require a pod client: %v", err)
	}
	if err := requireControllerAutoscalingPodClient(true, "apexload", nil); err != nil {
		t.Fatalf("namespace and client present: %v", err)
	}
	if err := requireControllerAutoscalingPodClient(true, " ", nil); err == nil || !strings.Contains(err.Error(), "namespace") {
		t.Fatalf("missing namespace must refuse startup, got %v", err)
	}
	clientErr := errors.New("KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT are required")
	if err := requireControllerAutoscalingPodClient(true, "apexload", clientErr); err == nil || !errors.Is(err, clientErr) {
		t.Fatalf("a failed in-cluster client must refuse startup, got %v", err)
	}
}
