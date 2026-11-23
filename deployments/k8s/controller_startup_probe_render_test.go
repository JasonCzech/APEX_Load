package k8s_test

import (
	"bytes"
	"io"
	"os/exec"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type controllerProbe struct {
	HTTPGet *struct {
		Path string `yaml:"path"`
		Port string `yaml:"port"`
	} `yaml:"httpGet"`
	PeriodSeconds    int `yaml:"periodSeconds"`
	TimeoutSeconds   int `yaml:"timeoutSeconds"`
	FailureThreshold int `yaml:"failureThreshold"`
}

type controllerProbeContainer struct {
	Name           string           `yaml:"name"`
	StartupProbe   *controllerProbe `yaml:"startupProbe"`
	ReadinessProbe *controllerProbe `yaml:"readinessProbe"`
	LivenessProbe  *controllerProbe `yaml:"livenessProbe"`
}

type controllerProbeDocument struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name string `yaml:"name"`
	} `yaml:"metadata"`
	Spec struct {
		Template struct {
			Spec struct {
				Containers []controllerProbeContainer `yaml:"containers"`
			} `yaml:"spec"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

// renderControllerContainer renders the chart and returns the controller
// Deployment's controller container (or the helm error output).
func renderControllerContainer(t *testing.T, extraArgs ...string) (*controllerProbeContainer, string, error) {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is required to render the chart")
	}
	args := []string{
		"template", "apexload", "../helm/apexload",
		"--set", "image.registry=registry.example.net",
		"--set", "ingress.host=apexload.example.net",
		"--set", "dataPlatform.azureStorageAccount=apexloadstorage",
		"--set", "dataPlatform.keyVaultUrl=https://apexload.vault.azure.net",
		"--set", "workloadIdentity.controllerClientId=00000000-0000-0000-0000-000000000001",
		"--set", "workloadIdentity.generatorClientId=00000000-0000-0000-0000-000000000002",
		"--set", "importAssets.persistence.existingClaim=apexload-import-assets",
	}
	output, err := exec.Command(helm, append(args, extraArgs...)...).CombinedOutput()
	if err != nil {
		return nil, string(output), err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(output))
	for {
		var document controllerProbeDocument
		if err := decoder.Decode(&document); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("decode rendered manifest: %v", err)
		}
		if document.Kind != "Deployment" || !strings.Contains(document.Metadata.Name, "controller") {
			continue
		}
		for i := range document.Spec.Template.Spec.Containers {
			container := document.Spec.Template.Spec.Containers[i]
			if container.LivenessProbe != nil && container.LivenessProbe.HTTPGet != nil && container.LivenessProbe.HTTPGet.Path == "/api/v1/system/health" {
				return &container, "", nil
			}
		}
	}
	t.Fatal("no controller container with the health liveness probe rendered")
	return nil, "", nil
}

// The controller's startup probe hits the liveness endpoint and, by default,
// allows 30 minutes (10 s x 180) for a first start that builds the baseline
// on a slow database; liveness and readiness are unchanged.
func TestControllerStartupProbeDefaultsAllowASlowFirstStart(t *testing.T) {
	container, output, err := renderControllerContainer(t)
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, output)
	}
	probe := container.StartupProbe
	if probe == nil || probe.HTTPGet == nil || probe.HTTPGet.Path != "/api/v1/system/health" || probe.HTTPGet.Port != "http" {
		t.Fatalf("startupProbe = %+v", probe)
	}
	if probe.PeriodSeconds != 10 || probe.TimeoutSeconds != 3 || probe.FailureThreshold != 180 || probe.PeriodSeconds*probe.FailureThreshold != 1800 {
		t.Fatalf("startupProbe allowance = %+v, want 10 s x 180", probe)
	}
	if live := container.LivenessProbe; live.PeriodSeconds != 20 || live.TimeoutSeconds != 3 {
		t.Fatalf("livenessProbe changed: %+v", live)
	}
	if ready := container.ReadinessProbe; ready == nil || ready.HTTPGet == nil || ready.HTTPGet.Path != "/api/v1/system/readiness" || ready.PeriodSeconds != 10 || ready.FailureThreshold != 3 {
		t.Fatalf("readinessProbe changed: %+v", ready)
	}
}

// The allowance is configurable, the probe can be turned off, and values
// below 1 are rejected by the schema.
func TestControllerStartupProbeValues(t *testing.T) {
	container, output, err := renderControllerContainer(t, "--set", "controller.startupProbe.periodSeconds=15", "--set", "controller.startupProbe.failureThreshold=240")
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, output)
	}
	if probe := container.StartupProbe; probe == nil || probe.PeriodSeconds != 15 || probe.FailureThreshold != 240 {
		t.Fatalf("startupProbe = %+v", probe)
	}
	container, output, err = renderControllerContainer(t, "--set", "controller.startupProbe.enabled=false")
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, output)
	}
	if container.StartupProbe != nil {
		t.Fatalf("a disabled startupProbe rendered: %+v", container.StartupProbe)
	}
	if _, output, err := renderControllerContainer(t, "--set", "controller.startupProbe.failureThreshold=0"); err == nil || !strings.Contains(output, "failureThreshold") {
		t.Fatalf("failureThreshold=0 accepted: %v\n%s", err, output)
	}
}
