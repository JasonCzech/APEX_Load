package k8s_test

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type scaleOutEnv struct {
	Name      string `yaml:"name"`
	Value     string `yaml:"value"`
	ValueFrom *struct {
		FieldRef *struct {
			FieldPath string `yaml:"fieldPath"`
		} `yaml:"fieldRef"`
	} `yaml:"valueFrom"`
}

type scaleOutDoc struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name        string            `yaml:"name"`
		Annotations map[string]string `yaml:"annotations"`
	} `yaml:"metadata"`
	Data  map[string]string `yaml:"data"`
	Rules []struct {
		Resources     []string `yaml:"resources"`
		ResourceNames []string `yaml:"resourceNames"`
		Verbs         []string `yaml:"verbs"`
	} `yaml:"rules"`
	Spec struct {
		Replicas *int `yaml:"replicas"`
		Selector any  `yaml:"selector"`
		Ports    []struct {
			Name       string `yaml:"name"`
			Port       int    `yaml:"port"`
			TargetPort any    `yaml:"targetPort"`
		} `yaml:"ports"`
		PodSelector *struct {
			MatchLabels map[string]string `yaml:"matchLabels"`
		} `yaml:"podSelector"`
		Rules []struct {
			HTTP struct {
				Paths []struct {
					Path     string `yaml:"path"`
					PathType string `yaml:"pathType"`
					Backend  struct {
						Service struct {
							Name string `yaml:"name"`
						} `yaml:"service"`
					} `yaml:"backend"`
				} `yaml:"paths"`
			} `yaml:"http"`
		} `yaml:"rules"`
		Ingress []struct {
			From []struct {
				PodSelector *struct {
					MatchLabels map[string]string `yaml:"matchLabels"`
				} `yaml:"podSelector"`
			} `yaml:"from"`
			Ports []struct {
				Protocol string `yaml:"protocol"`
				Port     int    `yaml:"port"`
			} `yaml:"ports"`
		} `yaml:"ingress"`
		Egress []struct {
			To []struct {
				PodSelector *struct {
					MatchLabels map[string]string `yaml:"matchLabels"`
				} `yaml:"podSelector"`
			} `yaml:"to"`
			Ports []struct {
				Protocol string `yaml:"protocol"`
				Port     int    `yaml:"port"`
			} `yaml:"ports"`
		} `yaml:"egress"`
		Template struct {
			Spec struct {
				TerminationGracePeriodSeconds *int  `yaml:"terminationGracePeriodSeconds"`
				AutomountServiceAccountToken  *bool `yaml:"automountServiceAccountToken"`
				Containers                    []struct {
					Name    string        `yaml:"name"`
					Image   string        `yaml:"image"`
					Env     []scaleOutEnv `yaml:"env"`
					EnvFrom []any         `yaml:"envFrom"`
					Ports   []struct {
						Name          string `yaml:"name"`
						ContainerPort int    `yaml:"containerPort"`
					} `yaml:"ports"`
					StartupProbe *struct {
						HTTPGet *struct {
							Scheme string `yaml:"scheme"`
						} `yaml:"httpGet"`
					} `yaml:"startupProbe"`
					ReadinessProbe *struct {
						HTTPGet *struct {
							Scheme string `yaml:"scheme"`
						} `yaml:"httpGet"`
					} `yaml:"readinessProbe"`
					LivenessProbe *struct {
						HTTPGet *struct {
							Scheme string `yaml:"scheme"`
						} `yaml:"httpGet"`
					} `yaml:"livenessProbe"`
					VolumeMounts []struct {
						Name      string `yaml:"name"`
						MountPath string `yaml:"mountPath"`
						ReadOnly  bool   `yaml:"readOnly"`
					} `yaml:"volumeMounts"`
				} `yaml:"containers"`
				Volumes []struct {
					Name   string `yaml:"name"`
					Secret *struct {
						SecretName  string `yaml:"secretName"`
						DefaultMode *int   `yaml:"defaultMode"`
						Items       []struct {
							Key  string `yaml:"key"`
							Path string `yaml:"path"`
						} `yaml:"items"`
					} `yaml:"secret"`
				} `yaml:"volumes"`
			} `yaml:"spec"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

func decodeScaleOutDocs(t *testing.T, data []byte) []scaleOutDoc {
	t.Helper()
	var docs []scaleOutDoc
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc scaleOutDoc
		if err := dec.Decode(&doc); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("decode rendered manifest: %v\n%s", err, data)
		}
		docs = append(docs, doc)
	}
	return docs
}

// scaleOutPeerPort is the default dedicated controller peer port (SO-67).
const scaleOutPeerPort = 8090

func assertScaleOutRenderedDocs(t *testing.T, docs []scaleOutDoc, wantReplicas int, wantMaxSlots int, wantWorkerSlotCount int, wantSlot1GenReplicas int, wantScheme string) {
	t.Helper()
	var (
		sawController         bool
		sawControllerPDB      bool
		sawActiveService      bool
		sawInternalDenySvc    bool
		sawEndpointSlice      bool
		sawIngress            bool
		sawNetworkPolicy      bool
		sawControllerPeer     bool
		sawSlotGeneratorsNetp bool
		sawSlotConfigMap      bool
		sawEndpointRole       bool
		sawPeerPortRule       bool
	)
	slotCtrlSvcs := make(map[string]bool)
	slotCtrlSlices := make(map[string]bool)
	slotGenSvcs := make(map[string]bool)
	slotGenSts := make(map[string]bool)
	slotGenImages := make(map[string]string)
	slotGenPDBs := make(map[string]bool)
	slot0GenImage := ""
	for _, doc := range docs {
		if doc.Kind == "Service" {
			// SO-67: no Service may expose the controller peer port.
			for _, port := range doc.Spec.Ports {
				if port.Port == scaleOutPeerPort || fmt.Sprint(port.TargetPort) == "peer" || fmt.Sprint(port.TargetPort) == fmt.Sprint(scaleOutPeerPort) {
					t.Fatalf("Service %s exposes the controller peer port: %+v", doc.Metadata.Name, port)
				}
			}
		}
		switch {
		case doc.Kind == "ConfigMap" && doc.Metadata.Name == "apexload-data-platform":
			if strings.Contains(doc.Data["APEXLOAD_GENERATORS"], "-slot-{slot}") {
				sawSlotConfigMap = true
			}
		case doc.Kind == "Role" && doc.Metadata.Name == "apexload-controller-active-endpoint":
			have := make(map[string]bool)
			for _, rule := range doc.Rules {
				for _, rn := range rule.ResourceNames {
					have[rn] = true
				}
			}
			sawEndpointRole = have["apexload-controller-active"]
			for slot := 1; slot <= wantWorkerSlotCount; slot++ {
				if !have[fmt.Sprintf("apexload-controller-slot-%d", slot)] {
					sawEndpointRole = false
				}
			}
		case doc.Kind == "Deployment" && doc.Metadata.Name == "apexload-controller":
			sawController = true
			if doc.Spec.Template.Spec.TerminationGracePeriodSeconds == nil || *doc.Spec.Template.Spec.TerminationGracePeriodSeconds != 90 {
				t.Fatalf("controller terminationGracePeriodSeconds = %v, want 90", doc.Spec.Template.Spec.TerminationGracePeriodSeconds)
			}
			if wantReplicas >= 0 {
				if doc.Spec.Replicas == nil || *doc.Spec.Replicas != wantReplicas {
					t.Fatalf("controller replicas = %v, want %d", doc.Spec.Replicas, wantReplicas)
				}
			} else if doc.Spec.Replicas != nil {
				t.Fatalf("expected controller spec.replicas omitted under KEDA autoscaling, got %d", *doc.Spec.Replicas)
			}
			if len(doc.Spec.Template.Spec.Containers) == 0 {
				t.Fatal("controller Deployment has no containers")
			}
			c := doc.Spec.Template.Spec.Containers[0]
			envs := make(map[string]scaleOutEnv, len(c.Env))
			for _, e := range c.Env {
				envs[e.Name] = e
			}
			if envs["APEXLOAD_CONTROLLER_HA"].Value != "true" {
				t.Fatalf("APEXLOAD_CONTROLLER_HA = %q, want true", envs["APEXLOAD_CONTROLLER_HA"].Value)
			}
			if envs["APEXLOAD_CONTROLLER_SCALE_OUT"].Value != "true" {
				t.Fatalf("APEXLOAD_CONTROLLER_SCALE_OUT = %q, want true", envs["APEXLOAD_CONTROLLER_SCALE_OUT"].Value)
			}
			if wantMax := fmt.Sprintf("%d", wantMaxSlots); envs["APEXLOAD_CONTROLLER_MAX_SLOTS"].Value != wantMax {
				t.Fatalf("APEXLOAD_CONTROLLER_MAX_SLOTS = %q, want %s", envs["APEXLOAD_CONTROLLER_MAX_SLOTS"].Value, wantMax)
			}
			standbysVal, convErr := strconv.Atoi(strings.TrimSpace(envs["APEXLOAD_CONTROLLER_STANDBYS"].Value))
			if convErr != nil || standbysVal < 1 {
				t.Fatalf("APEXLOAD_CONTROLLER_STANDBYS = %q, want integer >= 1 (err=%v)", envs["APEXLOAD_CONTROLLER_STANDBYS"].Value, convErr)
			}
			if wantReplicas >= 0 && wantReplicas < wantMaxSlots+standbysVal {
				t.Fatalf("fixed-mode controller replicas = %d < maxSlots (%d) + standbys (%d)", wantReplicas, wantMaxSlots, standbysVal)
			}
			if envs["APEXLOAD_CONTROLLER_PEER_KEY_FILE"].Value != "/var/run/secrets/apexload-peer/peer.key" {
				t.Fatalf("APEXLOAD_CONTROLLER_PEER_KEY_FILE = %q", envs["APEXLOAD_CONTROLLER_PEER_KEY_FILE"].Value)
			}
			assertScaleOutPeerTransportSecurity(t, doc, envs)
			// SO-67: the peer hop listens on its own port.
			if envs["APEXLOAD_CONTROLLER_PEER_ADDR"].Value != fmt.Sprintf(":%d", scaleOutPeerPort) {
				t.Fatalf("APEXLOAD_CONTROLLER_PEER_ADDR = %q, want :%d", envs["APEXLOAD_CONTROLLER_PEER_ADDR"].Value, scaleOutPeerPort)
			}
			sawPeerContainerPort := false
			for _, port := range c.Ports {
				if port.Name == "peer" && port.ContainerPort == scaleOutPeerPort {
					sawPeerContainerPort = true
				}
			}
			if !sawPeerContainerPort {
				t.Fatalf("controller container missing peer port %d: %+v", scaleOutPeerPort, c.Ports)
			}
			if wantScheme != "" && envs["APEXLOAD_CONTROLLER_PEER_SCHEME"].Value != wantScheme {
				t.Fatalf("APEXLOAD_CONTROLLER_PEER_SCHEME = %q, want %q", envs["APEXLOAD_CONTROLLER_PEER_SCHEME"].Value, wantScheme)
			}
			if strings.Contains(stringFromEnvFrom(c.EnvFrom), "apexload-controller-peer") {
				t.Fatal("peer secret must never be injected via envFrom")
			}
			mounted := false
			for _, vm := range c.VolumeMounts {
				if vm.Name == "controller-peer-key" {
					mounted = true
					if vm.MountPath != "/var/run/secrets/apexload-peer" || !vm.ReadOnly {
						t.Fatalf("unexpected peer key volumeMount: %+v", vm)
					}
				}
			}
			if !mounted {
				t.Fatal("missing controller-peer-key volumeMount")
			}
			volOK := false
			for _, vol := range doc.Spec.Template.Spec.Volumes {
				if vol.Name == "controller-peer-key" && vol.Secret != nil {
					if vol.Secret.SecretName != "apexload-controller-peer" || vol.Secret.DefaultMode == nil || *vol.Secret.DefaultMode != 0o440 {
						t.Fatalf("unexpected peer secret volume: %+v", vol.Secret)
					}
					if len(vol.Secret.Items) != 1 || vol.Secret.Items[0].Key != "peer.key" || vol.Secret.Items[0].Path != "peer.key" {
						t.Fatalf("unexpected peer secret items: %+v", vol.Secret.Items)
					}
					volOK = true
				}
			}
			if !volOK {
				t.Fatal("missing controller-peer-key Secret volume")
			}
		case doc.Kind == "Service" && doc.Metadata.Name == "apexload-controller-active":
			sawActiveService = true
			if doc.Spec.Selector != nil {
				t.Fatalf("apexload-controller-active should stay selectorless, got %+v", doc.Spec.Selector)
			}
		case doc.Kind == "EndpointSlice" && doc.Metadata.Name == "apexload-controller-active":
			sawEndpointSlice = true
		case doc.Kind == "Service" && strings.HasPrefix(doc.Metadata.Name, "apexload-controller-slot-"):
			if doc.Spec.Selector != nil {
				t.Fatalf("%s should stay selectorless, got %+v", doc.Metadata.Name, doc.Spec.Selector)
			}
			slotCtrlSvcs[doc.Metadata.Name] = true
		case doc.Kind == "EndpointSlice" && strings.HasPrefix(doc.Metadata.Name, "apexload-controller-slot-"):
			slotCtrlSlices[doc.Metadata.Name] = true
		case doc.Kind == "Service" && strings.HasPrefix(doc.Metadata.Name, "apexload-generator-slot-"):
			slotGenSvcs[doc.Metadata.Name] = true
		case doc.Kind == "PodDisruptionBudget" && doc.Metadata.Name == "apexload-controller":
			sawControllerPDB = true
		case doc.Kind == "PodDisruptionBudget" && strings.HasPrefix(doc.Metadata.Name, "apexload-generator-slot-"):
			slotGenPDBs[doc.Metadata.Name] = true
		case doc.Kind == "StatefulSet" && doc.Metadata.Name == "apexload-generator":
			if len(doc.Spec.Template.Spec.Containers) > 0 {
				slot0GenImage = strings.TrimSpace(doc.Spec.Template.Spec.Containers[0].Image)
			}
		case doc.Kind == "StatefulSet" && strings.HasPrefix(doc.Metadata.Name, "apexload-generator-slot-"):
			wantGenReplicas := 0
			if doc.Metadata.Name == "apexload-generator-slot-1" {
				wantGenReplicas = wantSlot1GenReplicas
			}
			if doc.Spec.Replicas == nil || *doc.Spec.Replicas != wantGenReplicas {
				t.Fatalf("worker generator %s replicas = %v, want %d", doc.Metadata.Name, doc.Spec.Replicas, wantGenReplicas)
			}
			if len(doc.Spec.Template.Spec.Containers) == 0 || strings.TrimSpace(doc.Spec.Template.Spec.Containers[0].Image) == "" {
				t.Fatalf("worker generator %s missing container image", doc.Metadata.Name)
			}
			slotGenImages[doc.Metadata.Name] = strings.TrimSpace(doc.Spec.Template.Spec.Containers[0].Image)
			slotGenSts[doc.Metadata.Name] = true
		case doc.Kind == "Service" && doc.Metadata.Name == "apexload-internal-deny":
			if sel, ok := doc.Spec.Selector.(map[string]any); ok && len(sel) > 0 {
				t.Fatalf("apexload-internal-deny Service must have no pod selector, got %+v", sel)
			}
			sawInternalDenySvc = true
		case doc.Kind == "Ingress" && doc.Metadata.Name == "apexload-controller":
			sawIngress = true
			if len(doc.Spec.Rules) == 0 || len(doc.Spec.Rules[0].HTTP.Paths) == 0 {
				t.Fatal("Ingress has no HTTP paths")
			}
			if _, hasSnippet := doc.Metadata.Annotations["nginx.ingress.kubernetes.io/configuration-snippet"]; hasSnippet {
				t.Fatalf("scale-out Ingress must not rely on configuration-snippet (blocked on AKS App Routing / modern ingress-nginx): %+v", doc.Metadata.Annotations)
			}
			sawGeneratorGateway := false
			sawSlotGateways := make(map[string]bool)
			sawRootCatchAll := false
			sawInternalDeny := false
			needInternalDenySvc := false
			for _, p := range doc.Spec.Rules[0].HTTP.Paths {
				if p.Path == "/internal" && (p.Backend.Service.Name == "deny-internal" || p.Backend.Service.Name == "apexload-internal-deny") {
					if sawRootCatchAll {
						t.Fatal("scale-out Ingress places / before /internal")
					}
					if p.Backend.Service.Name == "apexload-internal-deny" {
						needInternalDenySvc = true
					}
					sawInternalDeny = true
					continue
				}
				if strings.HasPrefix(p.Path, "/api/v1/generator-gateway/slots/") {
					if sawRootCatchAll {
						t.Fatalf("scale-out Ingress places / before %s", p.Path)
					}
					slotNum := strings.TrimPrefix(p.Path, "/api/v1/generator-gateway/slots/")
					wantSvc := "apexload-controller-slot-" + slotNum
					if p.Backend.Service.Name != wantSvc {
						t.Fatalf("scale-out Ingress path %q routes to %q, want %s", p.Path, p.Backend.Service.Name, wantSvc)
					}
					sawSlotGateways[p.Path] = true
					continue
				}
				if p.Path == "/api/v1/generator-gateway" {
					if sawRootCatchAll {
						t.Fatal("scale-out Ingress places / before /api/v1/generator-gateway")
					}
					if p.Backend.Service.Name != "apexload-controller-active" {
						t.Fatalf("scale-out Ingress path %q routes to %q, want apexload-controller-active", p.Path, p.Backend.Service.Name)
					}
					sawGeneratorGateway = true
					continue
				}
				if p.Path == "/" {
					sawRootCatchAll = true
				}
				if p.Backend.Service.Name != "apexload-controller" {
					t.Fatalf("scale-out Ingress path %q routes to %q, want apexload-controller", p.Path, p.Backend.Service.Name)
				}
			}
			if !sawInternalDeny {
				t.Fatalf("scale-out Ingress must block /internal externally (annotations=%+v paths=%+v)", doc.Metadata.Annotations, doc.Spec.Rules[0].HTTP.Paths)
			}
			if needInternalDenySvc && !sawInternalDenySvc {
				t.Fatal("scale-out Ingress routes /internal to apexload-internal-deny, but selectorless Service apexload-internal-deny was not rendered")
			}
			if !sawGeneratorGateway {
				t.Fatal("scale-out Ingress missing /api/v1/generator-gateway route to apexload-controller-active")
			}
			for slot := 1; slot <= wantWorkerSlotCount; slot++ {
				wantPath := fmt.Sprintf("/api/v1/generator-gateway/slots/%d", slot)
				if !sawSlotGateways[wantPath] {
					t.Fatalf("scale-out Ingress missing %s route", wantPath)
				}
			}
		case doc.Kind == "NetworkPolicy" && doc.Metadata.Name == "apexload-generator-ingress":
			if doc.Spec.PodSelector != nil && doc.Spec.PodSelector.MatchLabels["app.kubernetes.io/component"] == "generator" {
				sawSlotGeneratorsNetp = true
			}
		case doc.Kind == "NetworkPolicy" && doc.Metadata.Name == "apexload-controller-ingress":
			sawNetworkPolicy = true
			for _, rule := range doc.Spec.Ingress {
				fromControllers := false
				for _, from := range rule.From {
					if from.PodSelector != nil &&
						from.PodSelector.MatchLabels["app.kubernetes.io/name"] == "apexload-controller" &&
						from.PodSelector.MatchLabels["app.kubernetes.io/component"] == "controller" {
						fromControllers = true
					}
				}
				for _, port := range rule.Ports {
					if port.Protocol != "TCP" {
						continue
					}
					if fromControllers && port.Port == 8080 {
						sawControllerPeer = true
					}
					if port.Port == scaleOutPeerPort {
						// SO-67: only controller pods may reach the peer port.
						if !fromControllers {
							t.Fatalf("NetworkPolicy opens peer port %d to a non-controller source: %+v", scaleOutPeerPort, rule.From)
						}
						sawPeerPortRule = true
					}
				}
			}

		}
	}
	if !sawPeerPortRule {
		t.Fatalf("scale-out NetworkPolicy does not admit controller pods to peer port %d", scaleOutPeerPort)
	}
	if !sawController || !sawActiveService || !sawEndpointSlice || !sawIngress || !sawNetworkPolicy || !sawControllerPeer ||
		!sawSlotGeneratorsNetp || !sawSlotConfigMap || !sawEndpointRole ||
		len(slotCtrlSvcs) != wantWorkerSlotCount || len(slotCtrlSlices) != wantWorkerSlotCount || len(slotGenSvcs) != wantWorkerSlotCount || len(slotGenSts) != wantWorkerSlotCount {
		t.Fatalf("missing expected scale-out resources: controller=%v activeSvc=%v slice=%v ingress=%v netpol=%v peerRule=%v genNetpol=%v cfg=%v role=%v ctrlSvcs=%d ctrlSlices=%d genSvcs=%d genSts=%d (want %d)",
			sawController, sawActiveService, sawEndpointSlice, sawIngress, sawNetworkPolicy, sawControllerPeer,
			sawSlotGeneratorsNetp, sawSlotConfigMap, sawEndpointRole,
			len(slotCtrlSvcs), len(slotCtrlSlices), len(slotGenSvcs), len(slotGenSts), wantWorkerSlotCount)
	}
	if slot0GenImage == "" {
		t.Fatal("missing slot-0 apexload-generator image in rendered scale-out manifests")
	}
	for name, img := range slotGenImages {
		if img != slot0GenImage {
			t.Fatalf("worker generator %s image = %q, want %q (must match transformed slot-0 image)", name, img, slot0GenImage)
		}
		if img == "apexload-generator:0.1.0" {
			t.Fatalf("worker generator %s image = %q kept bare unqualified default tag", name, img)
		}
	}
	if sawControllerPDB && len(slotGenPDBs) != wantWorkerSlotCount {
		t.Fatalf("missing per-slot generator PDBs: got %d (%v), want %d", len(slotGenPDBs), slotGenPDBs, wantWorkerSlotCount)
	}
}

// assertScaleOutPeerTransportSecurity checks the SO-36 production rule on a
// rendered scale-out controller (every renderer here runs it with
// APEXLOAD_ENV=production): either mesh mTLS is attested, or the peer
// listener serves a mounted certificate (the peer-only pair, or the
// controller-wide pair it falls back to, never both), peers use https, and
// they verify it against a mounted peer CA.
func assertScaleOutPeerTransportSecurity(t *testing.T, doc scaleOutDoc, envs map[string]scaleOutEnv) {
	t.Helper()
	if envs["APEXLOAD_ENV"].Value != "production" {
		t.Fatalf("scale-out controller APEXLOAD_ENV = %q, want production", envs["APEXLOAD_ENV"].Value)
	}
	_, peerOnly := envs["APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE"]
	_, controllerWide := envs["APEXLOAD_CONTROLLER_TLS_CERT_FILE"]
	if peerOnly && controllerWide {
		t.Fatal("scale-out render sets both the peer-only and the controller-wide TLS certificate")
	}
	if envs["APEXLOAD_CONTROLLER_PEER_MESH_MTLS"].Value == "true" {
		return
	}
	if envs["APEXLOAD_CONTROLLER_PEER_SCHEME"].Value != "https" {
		t.Fatalf("scale-out render without mesh attestation has APEXLOAD_CONTROLLER_PEER_SCHEME = %q, want https", envs["APEXLOAD_CONTROLLER_PEER_SCHEME"].Value)
	}
	if envs["APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME"].Value == "" {
		t.Fatal("scale-out render without mesh attestation has no APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME")
	}
	c := doc.Spec.Template.Spec.Containers[0]
	certEnvs := []string{"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE", "APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE"}
	if controllerWide {
		certEnvs = []string{"APEXLOAD_CONTROLLER_TLS_CERT_FILE", "APEXLOAD_CONTROLLER_TLS_KEY_FILE"}
	}
	for _, name := range append(certEnvs, "APEXLOAD_CONTROLLER_PEER_CA_FILE") {
		file := envs[name].Value
		if file == "" {
			t.Fatalf("scale-out render without mesh attestation is missing %s", name)
		}
		mountedFrom := ""
		for _, vm := range c.VolumeMounts {
			if vm.ReadOnly && strings.HasPrefix(file, strings.TrimSuffix(vm.MountPath, "/")+"/") {
				mountedFrom = vm.Name
			}
		}
		secretVolume := false
		for _, vol := range doc.Spec.Template.Spec.Volumes {
			if vol.Name == mountedFrom && vol.Secret != nil && vol.Secret.SecretName != "" {
				secretVolume = true
			}
		}
		if !secretVolume {
			t.Fatalf("%s=%q is not on a read-only Secret volume mount (mounts %+v)", name, file, c.VolumeMounts)
		}
	}
}

func stringFromEnvFrom(items []any) string {
	raw, _ := yaml.Marshal(items)
	return string(raw)
}

func TestKustomizeScaleOutOverlaysRenderAndKeepHABaselineIntact(t *testing.T) {
	kubectl, err := exec.LookPath("kubectl")
	if err != nil {
		t.Skip("kubectl is required for kustomize build")
	}
	for _, overlay := range []string{"onprem-scaleout", "aks-scaleout", "eks-scaleout"} {
		t.Run(overlay, func(t *testing.T) {
			out, err := exec.Command(kubectl, "kustomize", overlay).CombinedOutput()
			if err != nil {
				t.Fatalf("kubectl kustomize %s: %v\n%s", overlay, err, out)
			}
			wantSlot1GenReplicas := 0
			if overlay == "onprem-scaleout" {
				wantSlot1GenReplicas = 2
			}
			docs := decodeScaleOutDocs(t, out)
			assertScaleOutRenderedDocs(t, docs, 3, 2, 7, wantSlot1GenReplicas, "https")
			assertScaleOutOverlayPeerTLSSecretExample(t, overlay, docs)
			raw := string(out)
			if strings.Contains(raw, "minAvailable: 1") {
				t.Fatalf("%s controller PDB must not keep minAvailable: 1", overlay)
			}
			for _, want := range []string{"maxUnavailable: 1", "maxSurge: 1"} {
				if !strings.Contains(raw, want) {
					t.Fatalf("%s missing %q in rendered manifests", overlay, want)
				}
			}
		})
	}
	// Baseline HA overlays must remain completely free of scale-out configuration.
	for _, haOverlay := range []string{"onprem-ha", "aks-ha", "eks-ha"} {
		t.Run(haOverlay+"_unchanged", func(t *testing.T) {
			out, err := exec.Command(kubectl, "kustomize", haOverlay).CombinedOutput()
			if err != nil {
				t.Fatalf("kubectl kustomize %s: %v\n%s", haOverlay, err, out)
			}
			if bytes.Contains(out, []byte("APEXLOAD_CONTROLLER_SCALE_OUT")) {
				t.Fatalf("%s unexpectedly contains APEXLOAD_CONTROLLER_SCALE_OUT", haOverlay)
			}
		})
	}
	t.Run("onprem egress-policies.example.yaml covers worker generators and controller peers (API and peer ports)", func(t *testing.T) {
		raw, err := os.ReadFile("onprem/egress-policies.example.yaml")
		if err != nil {
			t.Fatalf("read onprem/egress-policies.example.yaml: %v", err)
		}
		var (
			sawGenEgress     bool
			sawCtrlToGen9090 bool
			sawCtrlPeer8080  bool
			sawCtrlPeerPort  bool
		)
		for _, doc := range decodeScaleOutDocs(t, raw) {
			if doc.Kind != "NetworkPolicy" {
				continue
			}
			switch doc.Metadata.Name {
			case "apexload-generator-egress":
				if doc.Spec.PodSelector != nil && doc.Spec.PodSelector.MatchLabels["app.kubernetes.io/component"] == "generator" {
					sawGenEgress = true
				}
			case "apexload-controller-egress":
				for _, rule := range doc.Spec.Egress {
					for _, to := range rule.To {
						if to.PodSelector == nil {
							continue
						}
						if to.PodSelector.MatchLabels["app.kubernetes.io/component"] == "generator" {
							for _, p := range rule.Ports {
								if p.Protocol == "TCP" && p.Port == 9090 {
									sawCtrlToGen9090 = true
								}
							}
						}
						if to.PodSelector.MatchLabels["app.kubernetes.io/name"] == "apexload-controller" {
							for _, p := range rule.Ports {
								if p.Protocol == "TCP" && p.Port == 8080 {
									sawCtrlPeer8080 = true
								}
								if p.Protocol == "TCP" && p.Port == scaleOutPeerPort {
									sawCtrlPeerPort = true
								}
							}
						}
					}
				}
			}
		}
		if !sawGenEgress || !sawCtrlToGen9090 || !sawCtrlPeer8080 || !sawCtrlPeerPort {
			t.Fatalf("unexpected onprem egress policies: genEgress=%v ctrlToGen9090=%v ctrlPeer8080=%v ctrlPeer%d=%v", sawGenEgress, sawCtrlToGen9090, sawCtrlPeer8080, scaleOutPeerPort, sawCtrlPeerPort)
		}
	})
}

// assertScaleOutOverlayPeerTLSSecretExample checks that an overlay's
// peer-tls-secret.example.yaml documents the Secret, keys and SAN the
// rendered controller mounts and verifies (SO-36).
func assertScaleOutOverlayPeerTLSSecretExample(t *testing.T, overlay string, docs []scaleOutDoc) {
	t.Helper()
	raw, err := os.ReadFile(overlay + "/peer-tls-secret.example.yaml")
	if err != nil {
		t.Fatalf("read %s/peer-tls-secret.example.yaml: %v", overlay, err)
	}
	var example struct {
		Kind     string `yaml:"kind"`
		Metadata struct {
			Name string `yaml:"name"`
		} `yaml:"metadata"`
		StringData map[string]string `yaml:"stringData"`
	}
	if err := yaml.Unmarshal(raw, &example); err != nil {
		t.Fatalf("parse %s/peer-tls-secret.example.yaml: %v", overlay, err)
	}
	if example.Kind != "Secret" {
		t.Fatalf("%s peer TLS example kind = %q, want Secret", overlay, example.Kind)
	}
	for _, key := range []string{"tls.crt", "tls.key", "ca.crt"} {
		if _, ok := example.StringData[key]; !ok {
			t.Fatalf("%s peer TLS example lacks key %s", overlay, key)
		}
	}
	for _, doc := range docs {
		if doc.Kind != "Deployment" || doc.Metadata.Name != "apexload-controller" {
			continue
		}
		serverName := ""
		for _, e := range doc.Spec.Template.Spec.Containers[0].Env {
			if e.Name == "APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME" {
				serverName = e.Value
			}
		}
		if serverName == "" || !strings.Contains(string(raw), "DNS:"+serverName) || !strings.Contains(string(raw), "- "+serverName) {
			t.Fatalf("%s peer TLS example does not issue the SAN %q peers verify", overlay, serverName)
		}
		for _, vol := range doc.Spec.Template.Spec.Volumes {
			if vol.Name != "controller-peer-tls" {
				continue
			}
			if vol.Secret == nil || vol.Secret.SecretName != example.Metadata.Name {
				t.Fatalf("%s controller-peer-tls volume = %+v, want Secret %s", overlay, vol.Secret, example.Metadata.Name)
			}
			for _, item := range vol.Secret.Items {
				if _, ok := example.StringData[item.Key]; !ok {
					t.Fatalf("%s mounts key %s that the example Secret lacks", overlay, item.Key)
				}
			}
			return
		}
	}
	t.Fatalf("%s controller has no controller-peer-tls volume", overlay)
}

func TestHelmControllerScaleOutRenderingAndPrerequisites(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is required to render the chart")
	}
	baseArgs := func(extra ...string) []string {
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
		return append(args, extra...)
	}
	// SO-36: the chart runs controllers with APEXLOAD_ENV=production, so a
	// scale-out render needs peer TLS (certificate + CA) or mesh attestation.
	peerTLSArgs := []string{
		"--set", "controller.scaleOut.peerListenerTLSSecretName=apexload-controller-peer-tls",
		"--set", "controller.scaleOut.peerCASecretName=apexload-controller-peer-tls",
	}
	meshArgs := []string{"--set", "controller.scaleOut.peerMeshMTLS=true"}
	scaleOutArgs := func(security []string, extra ...string) []string {
		return baseArgs(append(append([]string{}, security...), extra...)...)
	}

	t.Run("disabled by default matches HA baseline", func(t *testing.T) {
		out, err := exec.Command(helm, baseArgs("--set", "controller.ha.enabled=true")...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		if bytes.Contains(out, []byte("APEXLOAD_CONTROLLER_SCALE_OUT")) {
			t.Fatal("default HA render must not enable APEXLOAD_CONTROLLER_SCALE_OUT")
		}
		for _, scaleOutPath := range []string{
			"/api/v1/system/deployment-targets",
			"/api/v1/system/cloud-connections",
			"/api/v1/system/clusters",
			"/api/v1/system/execution-targets",
			"/api/v1/system/controllers/slots",
		} {
			if bytes.Contains(out, []byte(scaleOutPath)) {
				t.Fatalf("default HA render must not include scale-out ingress path %s", scaleOutPath)
			}
		}
		assertIngressActiveControllerRoutes(t, bytes.NewReader(out))
		sawDeployment := false
		for _, doc := range decodeScaleOutDocs(t, out) {
			if doc.Kind == "Deployment" && doc.Metadata.Name == "apexload-controller" {
				sawDeployment = true
				if doc.Spec.Template.Spec.TerminationGracePeriodSeconds == nil || *doc.Spec.Template.Spec.TerminationGracePeriodSeconds != 45 {
					t.Fatalf("flag-off HA render terminationGracePeriodSeconds = %v, want 45", doc.Spec.Template.Spec.TerminationGracePeriodSeconds)
				}
			}
			if doc.Kind == "Role" && doc.Metadata.Name == "apexload-restart-controls" {
				for _, rule := range doc.Rules {
					if slices.Contains(rule.Resources, "pods") && slices.Contains(rule.Verbs, "patch") {
						t.Fatalf("flag-off HA render must not grant pods: patch on Role %s", doc.Metadata.Name)
					}
				}
			}
		}
		if !sawDeployment {
			t.Fatal("default HA render missing Deployment apexload-controller")
		}
	})

	t.Run("enabled defaults to 3 replicas and unified ingress", func(t *testing.T) {
		out, err := exec.Command(helm, scaleOutArgs(peerTLSArgs,
			"--set", "controller.ha.enabled=true",
			"--set", "controller.scaleOut.enabled=true",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		assertScaleOutRenderedDocs(t, decodeScaleOutDocs(t, out), 3, 2, 1, 0, "https")
	})

	t.Run("fixed maxSlots=4 standbys=1 sizes replicas=5 and 3 worker slots", func(t *testing.T) {
		out, err := exec.Command(helm, scaleOutArgs(meshArgs,
			"--set", "controller.ha.enabled=true",
			"--set", "controller.scaleOut.enabled=true",
			"--set", "controller.scaleOut.maxSlots=4",
			"--set", "controller.scaleOut.standbys=1",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		assertScaleOutRenderedDocs(t, decodeScaleOutDocs(t, out), 5, 4, 3, 0, "")
	})

	t.Run("peerListenerTLSSecretName wires the peer-only certificate, CA, https and the default server name; the API listener stays HTTP", func(t *testing.T) {
		out, err := exec.Command(helm, baseArgs(
			"--set", "controller.ha.enabled=true",
			"--set", "controller.scaleOut.enabled=true",
			"--set", "controller.scaleOut.peerCASecretName=apexload-peer-ca",
			"--set", "controller.scaleOut.peerCASecretKey=root.crt",
			"--set", "controller.scaleOut.peerListenerTLSSecretName=apexload-controller-peer-tls",
			"--set", "ingress.className=nginx",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		docs := decodeScaleOutDocs(t, out)
		assertScaleOutRenderedDocs(t, docs, 3, 2, 1, 0, "https")
		var (
			sawCtrlTLSChecks bool
			sawIngress       bool
		)
		for _, doc := range docs {
			if doc.Kind == "Ingress" && doc.Metadata.Name == "apexload-controller" {
				// The API listener stays plain HTTP behind the ingress.
				if proto, ok := doc.Metadata.Annotations["nginx.ingress.kubernetes.io/backend-protocol"]; ok {
					t.Fatalf("peer TLS must not change the ingress backend protocol, got %q", proto)
				}
				sawIngress = true
				continue
			}
			if doc.Kind != "Deployment" || doc.Metadata.Name != "apexload-controller" {
				continue
			}
			c := doc.Spec.Template.Spec.Containers[0]
			envs := make(map[string]scaleOutEnv, len(c.Env))
			for _, e := range c.Env {
				envs[e.Name] = e
			}
			if envs["APEXLOAD_CONTROLLER_PEER_CA_FILE"].Value != "/var/run/secrets/apexload-peer-ca/ca.crt" ||
				envs["APEXLOAD_CONTROLLER_PEER_SCHEME"].Value != "https" ||
				envs["APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME"].Value != "apexload-controller.default.svc.cluster.local" ||
				envs["APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE"].Value != "/var/run/secrets/apexload-controller-peer-tls/tls.crt" ||
				envs["APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE"].Value != "/var/run/secrets/apexload-controller-peer-tls/tls.key" {
				t.Fatalf("unexpected peer TLS/CA envs: %+v", envs)
			}
			if _, ok := envs["APEXLOAD_CONTROLLER_PEER_MESH_MTLS"]; ok {
				t.Fatal("peer TLS render must not attest mesh mTLS")
			}
			for _, unwanted := range []string{"APEXLOAD_CONTROLLER_TLS_CERT_FILE", "APEXLOAD_CONTROLLER_TLS_KEY_FILE"} {
				if _, ok := envs[unwanted]; ok {
					t.Fatalf("peer-only TLS render sets %s, which turns the API listener into HTTPS", unwanted)
				}
			}
			for name, probe := range map[string]*struct {
				HTTPGet *struct {
					Scheme string `yaml:"scheme"`
				} `yaml:"httpGet"`
			}{"startup": c.StartupProbe, "readiness": c.ReadinessProbe, "liveness": c.LivenessProbe} {
				if probe == nil || probe.HTTPGet == nil {
					t.Fatalf("missing %s probe", name)
				}
				if probe.HTTPGet.Scheme != "" && probe.HTTPGet.Scheme != "HTTP" {
					t.Fatalf("%s probe scheme = %q; the API listener stays HTTP with a peer-only certificate", name, probe.HTTPGet.Scheme)
				}
			}
			mounts := make(map[string]string)
			for _, vm := range c.VolumeMounts {
				if vm.ReadOnly {
					mounts[vm.Name] = vm.MountPath
				}
			}
			if mounts["controller-peer-ca"] != "/var/run/secrets/apexload-peer-ca" ||
				mounts["controller-peer-tls"] != "/var/run/secrets/apexload-controller-peer-tls" {
				t.Fatalf("missing readOnly peer TLS/CA mounts: %+v", mounts)
			}
			vols := make(map[string]string)
			for _, v := range doc.Spec.Template.Spec.Volumes {
				if v.Secret != nil {
					vols[v.Name] = v.Secret.SecretName
					if v.Name == "controller-peer-ca" && (len(v.Secret.Items) != 1 || v.Secret.Items[0].Key != "root.crt" || v.Secret.Items[0].Path != "ca.crt") {
						t.Fatalf("peer CA volume items = %+v, want root.crt -> ca.crt", v.Secret.Items)
					}
				}
			}
			if vols["controller-peer-ca"] != "apexload-peer-ca" || vols["controller-peer-tls"] != "apexload-controller-peer-tls" {
				t.Fatalf("missing peer TLS/CA secret volumes: %+v", vols)
			}
			sawCtrlTLSChecks = true
		}
		if !sawCtrlTLSChecks || !sawIngress {
			t.Fatalf("missing controller (%v) or ingress (%v)", sawCtrlTLSChecks, sawIngress)
		}
	})

	// Controller-wide TLS keeps its pre-SO-36 meaning: the API port serves
	// HTTPS (probes, NGINX backend-protocol) and the peer listener falls back
	// to the same certificate.
	t.Run("peerCASecretName and peerTLSSecretName wire mounts, env, default https scheme, SAN override, backend-protocol, and HTTPS probes", func(t *testing.T) {
		out, err := exec.Command(helm, baseArgs(
			"--set", "controller.ha.enabled=true",
			"--set", "controller.scaleOut.enabled=true",
			"--set", "controller.scaleOut.peerCASecretName=apexload-peer-ca",
			"--set", "controller.scaleOut.peerCASecretKey=root.crt",
			"--set", "controller.scaleOut.peerTLSSecretName=apexload-controller-tls",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		docs := decodeScaleOutDocs(t, out)
		assertScaleOutRenderedDocs(t, docs, 3, 2, 1, 0, "https")
		var (
			sawCtrlTLSChecks bool
			sawIngressHTTPS  bool
		)
		for _, doc := range docs {
			if doc.Kind == "Ingress" && doc.Metadata.Name == "apexload-controller" {
				if doc.Metadata.Annotations["nginx.ingress.kubernetes.io/backend-protocol"] != "HTTPS" {
					t.Fatalf("expected nginx.ingress.kubernetes.io/backend-protocol=HTTPS annotation, got: %+v", doc.Metadata.Annotations)
				}
				sawIngressHTTPS = true
				continue
			}
			if doc.Kind != "Deployment" || doc.Metadata.Name != "apexload-controller" {
				continue
			}
			c := doc.Spec.Template.Spec.Containers[0]
			envs := make(map[string]scaleOutEnv, len(c.Env))
			for _, e := range c.Env {
				envs[e.Name] = e
			}
			if envs["APEXLOAD_CONTROLLER_PEER_CA_FILE"].Value != "/var/run/secrets/apexload-peer-ca/ca.crt" ||
				envs["APEXLOAD_CONTROLLER_PEER_SCHEME"].Value != "https" ||
				envs["APEXLOAD_CONTROLLER_PEER_TLS_SERVER_NAME"].Value != "apexload-controller.default.svc.cluster.local" ||
				envs["APEXLOAD_CONTROLLER_TLS_CERT_FILE"].Value != "/var/run/secrets/apexload-controller-tls/tls.crt" ||
				envs["APEXLOAD_CONTROLLER_TLS_KEY_FILE"].Value != "/var/run/secrets/apexload-controller-tls/tls.key" {
				t.Fatalf("unexpected TLS/CA envs: %+v", envs)
			}
			if c.StartupProbe == nil || c.StartupProbe.HTTPGet == nil || c.StartupProbe.HTTPGet.Scheme != "HTTPS" ||
				c.ReadinessProbe == nil || c.ReadinessProbe.HTTPGet == nil || c.ReadinessProbe.HTTPGet.Scheme != "HTTPS" ||
				c.LivenessProbe == nil || c.LivenessProbe.HTTPGet == nil || c.LivenessProbe.HTTPGet.Scheme != "HTTPS" {
				t.Fatalf("expected HTTPS probes when peerTLSSecretName set: startup=%+v readiness=%+v liveness=%+v", c.StartupProbe, c.ReadinessProbe, c.LivenessProbe)
			}
			mounts := make(map[string]string)
			for _, vm := range c.VolumeMounts {
				if vm.ReadOnly {
					mounts[vm.Name] = vm.MountPath
				}
			}
			if mounts["controller-peer-ca"] != "/var/run/secrets/apexload-peer-ca" ||
				mounts["controller-tls"] != "/var/run/secrets/apexload-controller-tls" {
				t.Fatalf("missing readOnly TLS/CA mounts: %+v", mounts)
			}
			vols := make(map[string]string)
			for _, v := range doc.Spec.Template.Spec.Volumes {
				if v.Secret != nil {
					vols[v.Name] = v.Secret.SecretName
				}
			}
			if vols["controller-peer-ca"] != "apexload-peer-ca" || vols["controller-tls"] != "apexload-controller-tls" {
				t.Fatalf("missing TLS/CA secret volumes: %+v", vols)
			}
			for _, unwanted := range []string{"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE", "APEXLOAD_CONTROLLER_PEER_TLS_KEY_FILE", "APEXLOAD_CONTROLLER_PEER_MESH_MTLS"} {
				if _, ok := envs[unwanted]; ok {
					t.Fatalf("controller-wide TLS render sets %s", unwanted)
				}
			}
			sawCtrlTLSChecks = true
		}
		if !sawCtrlTLSChecks || !sawIngressHTTPS {
			t.Fatalf("missing controller (%v) or HTTPS ingress annotation (%v)", sawCtrlTLSChecks, sawIngressHTTPS)
		}
	})

	t.Run("peerMeshMTLS attests mesh mTLS without peer TLS secrets", func(t *testing.T) {
		out, err := exec.Command(helm, scaleOutArgs(meshArgs,
			"--set", "controller.ha.enabled=true",
			"--set", "controller.scaleOut.enabled=true",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		docs := decodeScaleOutDocs(t, out)
		assertScaleOutRenderedDocs(t, docs, 3, 2, 1, 0, "")
		for _, doc := range docs {
			if doc.Kind != "Deployment" || doc.Metadata.Name != "apexload-controller" {
				continue
			}
			envs := make(map[string]string)
			for _, e := range doc.Spec.Template.Spec.Containers[0].Env {
				envs[e.Name] = e.Value
			}
			if envs["APEXLOAD_CONTROLLER_PEER_MESH_MTLS"] != "true" {
				t.Fatalf("APEXLOAD_CONTROLLER_PEER_MESH_MTLS = %q, want true", envs["APEXLOAD_CONTROLLER_PEER_MESH_MTLS"])
			}
			for _, unwanted := range []string{"APEXLOAD_CONTROLLER_PEER_TLS_CERT_FILE", "APEXLOAD_CONTROLLER_PEER_CA_FILE", "APEXLOAD_CONTROLLER_PEER_SCHEME"} {
				if _, ok := envs[unwanted]; ok {
					t.Fatalf("mesh-only render sets %s", unwanted)
				}
			}
		}
	})

	t.Run("preserves higher explicit replicas and peerScheme", func(t *testing.T) {
		out, err := exec.Command(helm, scaleOutArgs(peerTLSArgs,
			"--set", "controller.ha.enabled=true",
			"--set", "controller.replicas=5",
			"--set", "controller.scaleOut.enabled=true",
			"--set", "controller.scaleOut.peerScheme=https",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		assertScaleOutRenderedDocs(t, decodeScaleOutDocs(t, out), 5, 2, 1, 0, "https")
	})

	t.Run("autoscaling enabled omits replicas and renders controller ScaledObject", func(t *testing.T) {
		out, err := exec.Command(helm, scaleOutArgs(meshArgs,
			"--set", "controller.ha.enabled=true",
			"--set", "controller.scaleOut.enabled=true",
			"--set", "controller.scaleOut.standbys=2",
			"--set", "controller.scaleOut.autoscaling.enabled=true",
			"--set", "pdb.enabled=true",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		assertScaleOutRenderedDocs(t, decodeScaleOutDocs(t, out), -1, 8, 7, 0, "")
		raw := string(out)
		for _, want := range []string{
			"name: apexload-controller",
			"minReplicaCount: 3",
			"maxReplicaCount: 10",
			"stabilizationWindowSeconds: 60",
			"metricName: apexload_controller_desired_replicas",
			"apexload_controller_autoscaling_valid_until",
			"maxUnavailable: 1",
		} {
			if !strings.Contains(raw, want) {
				t.Fatalf("expected %q in rendered controller autoscaling manifests:\n%s", want, raw)
			}
		}
		for _, unwanted := range []string{
			"apexload_controller_fleet_member",
			"or clamp_min(",
			"or vector(1)",
		} {
			if strings.Contains(raw, unwanted) {
				t.Fatalf("unexpected fallback %q in KEDA controller query (SO-12):\n%s", unwanted, raw)
			}
		}

		out16, err := exec.Command(helm, scaleOutArgs(meshArgs,
			"--set", "controller.ha.enabled=true",
			"--set", "controller.scaleOut.enabled=true",
			"--set", "controller.scaleOut.maxSlots=16",
			"--set", "controller.scaleOut.standbys=2",
			"--set", "controller.scaleOut.autoscaling.enabled=true",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template (maxSlots=16): %v\n%s", err, out16)
		}
		for _, want := range []string{"minReplicaCount: 3", "maxReplicaCount: 18"} {
			if !strings.Contains(string(out16), want) {
				t.Fatalf("expected %q when maxSlots=16 standbys=2", want)
			}
		}
	})

	t.Run("controller autoscaling renders TriggerAuthentication when generator keda disabled", func(t *testing.T) {
		out, err := exec.Command(helm, scaleOutArgs(meshArgs,
			"--set", "keda.enabled=false",
			"--set", "keda.azureMonitor.enabled=true",
			"--set", "keda.azureMonitor.serverAddress=https://amw.eastus.prometheus.monitor.azure.com",
			"--set", "keda.azureMonitor.identityId=11111111-1111-1111-1111-111111111111",
			"--set", "controller.ha.enabled=true",
			"--set", "controller.scaleOut.enabled=true",
			"--set", "controller.scaleOut.autoscaling.enabled=true",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		raw := string(out)
		if !strings.Contains(raw, "kind: TriggerAuthentication") || !strings.Contains(raw, "kind: ScaledObject") {
			t.Fatalf("expected both TriggerAuthentication and controller ScaledObject:\n%s", raw)
		}
	})

	t.Run("autoscaling with restartControls disabled renders Q2 pod RBAC and namespace env", func(t *testing.T) {
		out, err := exec.Command(helm, scaleOutArgs(peerTLSArgs,
			"--set", "controller.ha.enabled=true",
			"--set", "controller.scaleOut.enabled=true",
			"--set", "controller.scaleOut.autoscaling.enabled=true",
			"--set", "restartControls.enabled=false",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		docs := decodeScaleOutDocs(t, out)
		var (
			sawQ2Role    bool
			sawQ2Binding bool
			sawRestart   bool
			sawCtrlOK    bool
		)
		for _, doc := range docs {
			switch {
			case doc.Kind == "Role" && doc.Metadata.Name == "apexload-restart-controls":
				sawRestart = true
			case doc.Kind == "Role" && doc.Metadata.Name == "apexload-scaleout-q2-pods":
				for _, rule := range doc.Rules {
					if slices.Contains(rule.Resources, "pods") &&
						slices.Contains(rule.Verbs, "get") &&
						slices.Contains(rule.Verbs, "list") &&
						slices.Contains(rule.Verbs, "patch") {
						sawQ2Role = true
					}
				}
			case doc.Kind == "RoleBinding" && doc.Metadata.Name == "apexload-scaleout-q2-pods":
				sawQ2Binding = true
			case doc.Kind == "Deployment" && doc.Metadata.Name == "apexload-controller":
				if doc.Spec.Template.Spec.AutomountServiceAccountToken == nil || !*doc.Spec.Template.Spec.AutomountServiceAccountToken {
					t.Fatal("expected controller automountServiceAccountToken=true when scaleOut.autoscaling.enabled=true")
				}
				c := doc.Spec.Template.Spec.Containers[0]
				envs := make(map[string]scaleOutEnv, len(c.Env))
				for _, e := range c.Env {
					envs[e.Name] = e
				}
				nsEnv, ok := envs["APEXLOAD_K8S_NAMESPACE"]
				if !ok || nsEnv.ValueFrom == nil || nsEnv.ValueFrom.FieldRef == nil || nsEnv.ValueFrom.FieldRef.FieldPath != "metadata.namespace" {
					t.Fatalf("missing APEXLOAD_K8S_NAMESPACE downward API env: %+v", nsEnv)
				}
				sawCtrlOK = true
			}
		}
		if sawRestart || !sawQ2Role || !sawQ2Binding || !sawCtrlOK {
			t.Fatalf("unexpected Q2 RBAC render state: sawRestart=%v q2Role=%v q2Binding=%v ctrlOK=%v", sawRestart, sawQ2Role, sawQ2Binding, sawCtrlOK)
		}
	})

	t.Run("custom controllerDeployment sets explicit APEXLOAD_K8S_CONTROLLER_SELECTOR", func(t *testing.T) {
		out, err := exec.Command(helm, scaleOutArgs(meshArgs,
			"--set", "controller.ha.enabled=true",
			"--set", "controller.scaleOut.enabled=true",
			"--set", "controller.scaleOut.autoscaling.enabled=true",
			"--set", "restartControls.controllerDeployment=custom-controller",
		)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		var sawSelector bool
		for _, doc := range decodeScaleOutDocs(t, out) {
			if doc.Kind == "Deployment" && doc.Metadata.Name == "apexload-controller" {
				for _, e := range doc.Spec.Template.Spec.Containers[0].Env {
					if e.Name == "APEXLOAD_K8S_CONTROLLER_SELECTOR" && e.Value == "app.kubernetes.io/name=apexload-controller,app.kubernetes.io/component=controller" {
						sawSelector = true
					}
				}
			}
		}
		if !sawSelector {
			t.Fatal("expected APEXLOAD_K8S_CONTROLLER_SELECTOR env when restartControls.controllerDeployment is overridden")
		}
	})

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "requires ha",
			args: []string{"--set", "controller.scaleOut.enabled=true"},
			want: "controller.ha.enabled=true",
		},
		{
			name: "requires postgres",
			args: []string{"--set", "controller.ha.enabled=true", "--set", "controller.scaleOut.enabled=true", "--set", "dataPlatform.store=sqlite"},
			want: "dataPlatform.store=postgres",
		},
		{
			name: "requires redis",
			args: []string{"--set", "controller.ha.enabled=true", "--set", "controller.scaleOut.enabled=true", "--set", "dataPlatform.cacheBackend=memory"},
			want: "dataPlatform.cacheBackend=redis",
		},
		{
			name: "requires prometheusServerAddress when autoscaling enabled without azureMonitor",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerMeshMTLS=true",
				"--set", "controller.scaleOut.autoscaling.enabled=true",
				"--set", "keda.prometheusServerAddress=",
				"--set", "controller.scaleOut.autoscaling.prometheusServerAddress=",
			},
			want: "controller.scaleOut.autoscaling.prometheusServerAddress must be set to a non-placeholder value",
		},
		{
			name: "rejects empty peerSecretName when scaleOut enabled",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerSecretName=",
			},
			want: "minLength: got 0, want 1",
		},
		{
			name: "rejects placeholder peerSecretName when scaleOut enabled",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerSecretName=changeme",
			},
			want: "controller.scaleOut.peerSecretName must be set to a non-placeholder value",
		},
		{
			name: "rejects peerScheme=http when peerTLSSecretName is set",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerTLSSecretName=apexload-controller-peer-tls",
				"--set", "controller.scaleOut.peerCASecretName=apexload-controller-peer-tls",
				"--set", "controller.scaleOut.peerScheme=http",
			},
			want: "controller.scaleOut.peerScheme cannot be \"http\" when controller.scaleOut.peerTLSSecretName is set",
		},
		{
			name: "rejects peerScheme=http when peerListenerTLSSecretName is set",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerListenerTLSSecretName=apexload-controller-peer-tls",
				"--set", "controller.scaleOut.peerCASecretName=apexload-controller-peer-tls",
				"--set", "controller.scaleOut.peerScheme=http",
			},
			want: "controller.scaleOut.peerScheme cannot be \"http\" when controller.scaleOut.peerListenerTLSSecretName is set",
		},
		{
			name: "rejects ingress HTTP backend-protocol when peerTLSSecretName is set",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerTLSSecretName=apexload-controller-tls",
				"--set", "controller.scaleOut.peerCASecretName=apexload-peer-ca",
				"--set", "ingress.annotations.nginx\\.ingress\\.kubernetes\\.io/backend-protocol=HTTP",
			},
			want: "must be HTTPS when controller.scaleOut.peerTLSSecretName is set",
		},
		{
			name: "rejects peerTLSSecretName together with peerListenerTLSSecretName",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerTLSSecretName=apexload-controller-tls",
				"--set", "controller.scaleOut.peerListenerTLSSecretName=apexload-controller-peer-tls",
				"--set", "controller.scaleOut.peerCASecretName=apexload-peer-ca",
			},
			want: "controller.scaleOut.peerTLSSecretName and controller.scaleOut.peerListenerTLSSecretName are mutually exclusive",
		},
		// SO-36: production (the chart's only APEXLOAD_ENV) refuses a peer hop
		// without TLS + CA or mesh attestation.
		{
			name: "rejects scale-out without peer TLS or mesh attestation",
			args: []string{"--set", "controller.ha.enabled=true", "--set", "controller.scaleOut.enabled=true"},
			want: "controller.scaleOut.enabled requires TLS on the controller peer hop",
		},
		{
			name: "rejects peer-only TLS certificate without a peer CA",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerListenerTLSSecretName=apexload-controller-peer-tls",
			},
			want: "set controller.scaleOut.peerCASecretName and controller.scaleOut.peerListenerTLSSecretName",
		},
		{
			name: "rejects controller-wide TLS certificate without a peer CA",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerTLSSecretName=apexload-controller-tls",
			},
			want: "or controller.scaleOut.peerTLSSecretName (controller-wide TLS)",
		},
		{
			name: "rejects peer CA without a peer TLS certificate",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerCASecretName=apexload-controller-peer-tls",
			},
			want: "or controller.scaleOut.peerMeshMTLS=true",
		},
		{
			name: "rejects explicit peerMeshMTLS=false without peer TLS",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set", "controller.scaleOut.peerMeshMTLS=false",
			},
			want: "docs/ENTERPRISE_PLATFORM_RUNBOOK.md",
		},
		{
			name: "rejects a non-boolean peerMeshMTLS",
			args: []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.scaleOut.enabled=true",
				"--set-string", "controller.scaleOut.peerMeshMTLS=false",
			},
			want: "peerMeshMTLS",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := exec.Command(helm, baseArgs(tc.args...)...).CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.want) {
				t.Fatalf("expected failure containing %q, err=%v output:\n%s", tc.want, err, out)
			}
		})
	}
}
