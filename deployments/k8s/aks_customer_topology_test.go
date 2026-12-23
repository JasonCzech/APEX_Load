package k8s_test

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// rawManifests decodes a rendered multi-document stream into generic maps.
func rawManifests(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	var docs []map[string]any
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var doc map[string]any
		err := dec.Decode(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("decode rendered manifest: %v", err)
		}
		if doc != nil {
			docs = append(docs, doc)
		}
	}
	return docs
}

func rawManifest(t *testing.T, docs []map[string]any, kind, name string) map[string]any {
	t.Helper()
	for _, doc := range docs {
		meta, _ := doc["metadata"].(map[string]any)
		if doc["kind"] == kind && meta["name"] == name {
			return doc
		}
	}
	t.Fatalf("rendered output has no %s/%s", kind, name)
	return nil
}

// egressAllows reports whether a NetworkPolicy has an egress rule that pairs
// an ipBlock peer with the given TCP port. wantCIDR "" accepts any ipBlock.
func egressAllows(policy map[string]any, wantCIDR string, port int) bool {
	spec, _ := policy["spec"].(map[string]any)
	rules, _ := spec["egress"].([]any)
	for _, item := range rules {
		rule, _ := item.(map[string]any)
		peerOK := false
		peers, _ := rule["to"].([]any)
		for _, peer := range peers {
			peerMap, _ := peer.(map[string]any)
			block, ok := peerMap["ipBlock"].(map[string]any)
			if ok && (wantCIDR == "" || block["cidr"] == wantCIDR) {
				peerOK = true
			}
		}
		if !peerOK {
			continue
		}
		ports, _ := rule["ports"].([]any)
		for _, p := range ports {
			portMap, _ := p.(map[string]any)
			if portMap["protocol"] == "TCP" && portMap["port"] == port {
				return true
			}
		}
	}
	return false
}

func rawContainerEnv(t *testing.T, workload map[string]any, container string) map[string]string {
	t.Helper()
	spec, _ := workload["spec"].(map[string]any)
	tmpl, _ := spec["template"].(map[string]any)
	podSpec, _ := tmpl["spec"].(map[string]any)
	containers, _ := podSpec["containers"].([]any)
	for _, item := range containers {
		c, _ := item.(map[string]any)
		if c["name"] != container {
			continue
		}
		env := map[string]string{}
		vars, _ := c["env"].([]any)
		for _, v := range vars {
			entry, _ := v.(map[string]any)
			name, _ := entry["name"].(string)
			value, _ := entry["value"].(string)
			env[name] = value
		}
		return env
	}
	t.Fatalf("workload has no container %q", container)
	return nil
}

// The egress-locked examples must leave generators a way to reach load-test
// targets: through the proxy when the HTTP engine defaults to it, or directly
// to listed target CIDRs when it does not. The first shipped example set the
// engine to dial directly while allowing no direct targets, so every test
// timed out behind a healthy-looking deployment.
func TestAKSEgressLockedExamplesKeepLoadPathOpen(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is required")
	}
	base := filepath.Join("..", "helm", "apexload", "examples", "aks-egress-locked.yaml")
	direct := filepath.Join("..", "helm", "apexload", "examples", "aks-egress-locked-direct-targets.yaml")

	baseNoProxy := ""
	cases := []struct {
		name       string
		files      []string
		wantMode   string
		wantTarget string
	}{
		{name: "all load traffic through the proxy", files: []string{base}, wantMode: "system"},
		{name: "direct to listed targets", files: []string{base, direct}, wantMode: "none", wantTarget: "10.60.0.0/16"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lintArgs := []string{"lint", "../helm/apexload"}
			args := []string{"template", "locked", "../helm/apexload", "--namespace", "apexload"}
			for _, f := range tc.files {
				lintArgs = append(lintArgs, "-f", f)
				args = append(args, "-f", f)
			}
			if out, err := exec.Command(helm, lintArgs...).CombinedOutput(); err != nil {
				t.Fatalf("helm lint: %v\n%s", err, out)
			}
			out, err := exec.Command(helm, args...).CombinedOutput()
			if err != nil {
				t.Fatalf("helm template: %v\n%s", err, out)
			}
			if strings.Contains(string(out), "0.0.0.0/0") || strings.Contains(string(out), "::/0") {
				t.Fatal("egress-locked examples must not allow 0.0.0.0/0 or ::/0")
			}
			docs := rawManifests(t, out)
			genEnv := rawContainerEnv(t, rawManifest(t, docs, "StatefulSet", "apexload-generator"), "generator")
			genEgress := rawManifest(t, docs, "NetworkPolicy", "apexload-generator-egress")
			ctrlEgress := rawManifest(t, docs, "NetworkPolicy", "apexload-controller-egress")

			if got := genEnv["APEXLOAD_HTTP_PROXY_MODE_DEFAULT"]; got != tc.wantMode {
				t.Fatalf("generator APEXLOAD_HTTP_PROXY_MODE_DEFAULT = %q, want %q", got, tc.wantMode)
			}
			if len(tc.files) == 1 {
				baseNoProxy = genEnv["NO_PROXY"]
			}
			proxyOpen := genEnv["HTTPS_PROXY"] != "" && egressAllows(genEgress, "10.50.1.10/32", 3128)
			switch tc.wantMode {
			case "system":
				if !proxyOpen {
					t.Fatal("engine defaults to the proxy, but generators lack HTTPS_PROXY or an egress rule to the proxy")
				}
			case "none":
				if !egressAllows(genEgress, tc.wantTarget, 443) {
					t.Fatalf("engine dials targets directly, but generator egress does not allow TCP 443 to %s", tc.wantTarget)
				}
				if !egressAllows(ctrlEgress, tc.wantTarget, 443) {
					t.Fatalf("controller debug/local runs dial targets directly, but controller egress does not allow TCP 443 to %s", tc.wantTarget)
				}
				if !proxyOpen {
					t.Fatal("generators still need the proxy for token exchange; HTTPS_PROXY or its egress rule is missing")
				}
				// Non-engine clients follow NO_PROXY, and the overlay replaces
				// the base list, so it must keep the in-cluster entries too.
				if baseNoProxy == "" || !strings.HasPrefix(genEnv["NO_PROXY"], baseNoProxy+",") {
					t.Errorf("overlay noProxy must repeat the base list and append to it\nbase:    %s\noverlay: %s", baseNoProxy, genEnv["NO_PROXY"])
				}
				for _, entry := range []string{tc.wantTarget, ".sut.corp.example"} {
					if !strings.Contains(","+genEnv["NO_PROXY"]+",", ","+entry+",") {
						t.Errorf("generator NO_PROXY lacks %s: %s", entry, genEnv["NO_PROXY"])
					}
				}
			}
			// Both Redis flavours the guide documents must be reachable.
			for _, port := range []int{5432, 10000, 6380, 443} {
				if !egressAllows(ctrlEgress, "10.42.8.0/24", port) {
					t.Errorf("controller egress does not allow TCP %d to the private endpoint subnet", port)
				}
			}
		})
	}
}

// The customer's confirmed ingress path is an NGINX ingress controller in
// kube-system in front of an HA controller pair. Leader-only routes must go
// to the active-controller Service, and only the NGINX pods may reach the
// controller port.
func TestKubeSystemNginxOverHARoutesLeaderOnlyPathsToActiveController(t *testing.T) {
	kubectl, err := exec.LookPath("kubectl")
	if err != nil {
		t.Skip("kubectl is required")
	}
	overlayDir, err := os.MkdirTemp(".", ".tmp-topology-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(overlayDir) })
	overlay := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../aks-ha\ncomponents:\n  - ../components/ingress-class\n"
	if err := os.WriteFile(filepath.Join(overlayDir, "kustomization.yaml"), []byte(overlay), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(kubectl, "kustomize", overlayDir).CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl kustomize aks-ha + ingress-class: %v\n%s", err, out)
	}
	assertIngressActiveControllerRoutes(t, bytes.NewReader(out))

	docs := decodeCustomerNetDocs(t, out)
	ing := mustCustomerNetDoc(t, docs, "Ingress", "apexload-controller")
	if ing.Spec.IngressClassName != "nginx" {
		t.Fatalf("ingressClassName = %q, want nginx", ing.Spec.IngressClassName)
	}
	np := mustCustomerNetDoc(t, docs, "NetworkPolicy", "apexload-controller-ingress")
	if len(np.Spec.Ingress) == 0 || len(np.Spec.Ingress[0].From) == 0 {
		t.Fatalf("controller ingress policy has no peers: %#v", np.Spec.Ingress)
	}
	peer := np.Spec.Ingress[0].From[0]
	if peer.NamespaceSelector == nil || peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" {
		t.Fatalf("first ingress peer must select kube-system, got %#v", peer.NamespaceSelector)
	}
	if peer.PodSelector == nil || peer.PodSelector.MatchLabels["app.kubernetes.io/name"] != "ingress-nginx" {
		t.Fatalf("kube-system peer must also select the NGINX pods (same peer entry), got %#v", peer.PodSelector)
	}
	for _, other := range np.Spec.Ingress[0].From {
		if other.NamespaceSelector != nil && other.PodSelector == nil &&
			other.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] == "kube-system" {
			t.Fatal("a kube-system peer without a podSelector lets every kube-system pod reach the controller")
		}
	}
	active := mustCustomerNetDoc(t, docs, "Service", "apexload-controller-active")
	if active.Metadata.Namespace != "apexload" {
		t.Fatalf("active-controller Service namespace = %q", active.Metadata.Namespace)
	}
}

// A component resource without a namespace lands in whatever namespace the
// overlay or kubectl context supplies; the metrics Service must stay beside
// the controller it selects.
func TestExternalNginxComponentKeepsMetricsServiceInAppNamespace(t *testing.T) {
	kubectl, err := exec.LookPath("kubectl")
	if err != nil {
		t.Skip("kubectl is required")
	}
	overlayDir, err := os.MkdirTemp(".", ".tmp-topology-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(overlayDir) })
	overlay := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../aks\ncomponents:\n  - ../components/ingress-external-nginx\n"
	if err := os.WriteFile(filepath.Join(overlayDir, "kustomization.yaml"), []byte(overlay), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(kubectl, "kustomize", overlayDir).CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl kustomize: %v\n%s", err, out)
	}
	docs := decodeCustomerNetDocs(t, out)
	for _, name := range []string{"apexload-controller", "apexload-controller-metrics"} {
		svc := mustCustomerNetDoc(t, docs, "Service", name)
		if svc.Metadata.Namespace != "apexload" {
			t.Errorf("Service/%s namespace = %q, want apexload", name, svc.Metadata.Namespace)
		}
	}
}

// Combinations that used to render cleanly and then dropped or mis-routed
// all traffic must fail at render time with a message that names the fix.
func TestHelmRejectsCustomerNetworkCombinationsThatCannotWork(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is required")
	}
	lb := []string{
		"--set", "ingress.enabled=false",
		"--set", "controller.publicURL=https://apexload.corp.internal",
		"--set", "controller.service.type=LoadBalancer",
	}
	policy := []string{
		"--set", "networkPolicy.ingressNamespace=",
		"--set-json", `networkPolicy.ingressFrom=[{"cidr":"10.42.100.0/24"}]`,
	}
	local := []string{"--set", "controller.service.externalTrafficPolicy=Local"}
	internal := []string{"--set", "controller.service.internal=true"}
	join := func(parts ...[]string) []string {
		args := customerNetBaseHelmArgs()
		for _, part := range parts {
			args = append(args, part...)
		}
		return args
	}

	rejected := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "LoadBalancer without an explicit internal or public choice",
			args: join(lb, policy, local),
			want: "requires controller.service.internal",
		},
		{
			name: "internal flag contradicting the annotation",
			args: join(lb, policy, local, internal, []string{"--set-string", `controller.service.annotations.service\.beta\.kubernetes\.io/azure-load-balancer-internal=false`}),
			want: "contradicts",
		},
		{
			name: "internal annotation with a value Azure reads as public",
			args: join(lb, policy, local, []string{"--set-string", `controller.service.annotations.service\.beta\.kubernetes\.io/azure-load-balancer-internal=True`}),
			want: `must be exactly`,
		},
		{
			name: "NodePort behind the default namespace-only ingress policy",
			args: join([]string{"--set", "ingress.enabled=false", "--set", "controller.publicURL=https://apexload.corp.internal", "--set", "controller.service.type=NodePort", "--set", "controller.service.externalTrafficPolicy=Local"}),
			want: "requires networkPolicy.ingressFrom",
		},
		{
			name: "LoadBalancer with the chart Ingress left enabled and the default policy",
			args: join([]string{"--set", "controller.service.type=LoadBalancer"}, local, internal),
			want: "requires networkPolicy.ingressFrom",
		},
		{
			name: "HA behind a LoadBalancer with the chart Ingress left enabled",
			args: join([]string{"--set", "controller.service.type=LoadBalancer"}, policy, local, internal, []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.replicas=2",
				"--set", "dataPlatform.store=postgres",
				"--set", "importAssets.persistence.existingClaim=apexload-import-assets",
			}),
			want: "leader-only API calls",
		},
		{
			name: "internal flag on a ClusterIP Service",
			args: join(internal),
			want: "only valid when controller.service.type is LoadBalancer",
		},
		{
			name: "LoadBalancer behind the default namespace-only ingress policy",
			args: join(lb, local, internal),
			want: "requires networkPolicy.ingressFrom",
		},
		{
			name: "LoadBalancer with ingressFrom but no traffic policy",
			args: join(lb, policy, internal),
			want: "explicit controller.service.externalTrafficPolicy",
		},
		{
			name: "HA behind one load balancer over every replica",
			args: join(lb, policy, local, internal, []string{
				"--set", "controller.ha.enabled=true",
				"--set", "controller.replicas=2",
				"--set", "dataPlatform.store=postgres",
				"--set", "importAssets.persistence.existingClaim=apexload-import-assets",
			}),
			want: "leader-only API calls",
		},
		{
			name: "proxy without a no-proxy list",
			args: join([]string{"--set", "proxy.httpsProxy=http://proxy.corp.example:3128"}),
			want: "proxy.noProxy must be set",
		},
	}
	for _, tc := range rejected {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			out, err := exec.Command(helm, tc.args...).CombinedOutput()
			if err == nil {
				t.Fatalf("expected the render to fail, got success")
			}
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("failure does not mention %q:\n%s", tc.want, out)
			}
		})
	}

	t.Run("internal flag adds the Azure annotation", func(t *testing.T) {
		out, err := exec.Command(helm, join(lb, policy, local, internal)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		svc := mustCustomerNetDoc(t, decodeCustomerNetDocs(t, out), "Service", "apexload-controller")
		if svc.Spec.Type != "LoadBalancer" || svc.Metadata.Annotations["service.beta.kubernetes.io/azure-load-balancer-internal"] != "true" {
			t.Fatalf("expected an internal LoadBalancer, got type=%q annotations=%v", svc.Spec.Type, svc.Metadata.Annotations)
		}
	})

	t.Run("explicit public load balancer renders without the annotation", func(t *testing.T) {
		out, err := exec.Command(helm, join(lb, policy, local, []string{"--set", "controller.service.internal=false"})...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		svc := mustCustomerNetDoc(t, decodeCustomerNetDocs(t, out), "Service", "apexload-controller")
		if _, ok := svc.Metadata.Annotations["service.beta.kubernetes.io/azure-load-balancer-internal"]; ok {
			t.Fatalf("internal=false must not add the internal annotation: %v", svc.Metadata.Annotations)
		}
	})

	t.Run("HA behind a load balancer renders once leader routing is acknowledged", func(t *testing.T) {
		args := join(lb, policy, local, internal, []string{
			"--set", "controller.ha.enabled=true",
			"--set", "controller.replicas=2",
			"--set", "dataPlatform.store=postgres",
			"--set", "importAssets.persistence.existingClaim=apexload-import-assets",
			"--set", "controller.service.haLeaderRoutingHandled=true",
		})
		if out, err := exec.Command(helm, args...).CombinedOutput(); err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
	})

	t.Run("annotation-only internal load balancer still renders", func(t *testing.T) {
		args := join(lb, policy, local, []string{"--set-string", `controller.service.annotations.service\.beta\.kubernetes\.io/azure-load-balancer-internal=true`})
		if out, err := exec.Command(helm, args...).CombinedOutput(); err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
	})

	// The chart's Ingress reaches the pods directly and splits leader-only
	// paths itself, so an extra NodePort beside it must not be refused.
	t.Run("NodePort beside the chart Ingress renders, also under HA", func(t *testing.T) {
		args := join([]string{"--set", "controller.service.type=NodePort"})
		if out, err := exec.Command(helm, args...).CombinedOutput(); err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		args = append(args,
			"--set", "controller.ha.enabled=true",
			"--set", "controller.replicas=2",
			"--set", "dataPlatform.store=postgres",
			"--set", "importAssets.persistence.existingClaim=apexload-import-assets",
		)
		if out, err := exec.Command(helm, args...).CombinedOutput(); err != nil {
			t.Fatalf("helm template with HA: %v\n%s", err, out)
		}
	})

	t.Run("a proxy disabled for both roles needs no no-proxy list", func(t *testing.T) {
		args := join([]string{
			"--set", "proxy.httpsProxy=http://proxy.corp.example:3128",
			"--set", "proxy.controllerEnabled=false",
			"--set", "proxy.generatorEnabled=false",
		})
		if out, err := exec.Command(helm, args...).CombinedOutput(); err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
	})
}

// The chart does not own the CA ConfigMap, so rotating it needs an explicit
// pod-template change to restart the processes that cached the old bundle.
func TestHelmTrustedCARevisionRollsControllerAndGenerators(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is required")
	}
	render := func(revision string) []map[string]any {
		args := append(customerNetBaseHelmArgs(), "--set", "trustedCA.configMap=corp-ca", "--set", "javaVuser.enabled=true")
		if revision != "" {
			args = append(args, "--set-string", "trustedCA.revision="+revision)
		}
		out, err := exec.Command(helm, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		return rawManifests(t, out)
	}
	podAnnotations := func(workload map[string]any) map[string]any {
		spec, _ := workload["spec"].(map[string]any)
		tmpl, _ := spec["template"].(map[string]any)
		meta, _ := tmpl["metadata"].(map[string]any)
		annotations, _ := meta["annotations"].(map[string]any)
		return annotations
	}
	const key = "apexload.io/trusted-ca-revision"
	docs := render("2026-12-22")
	for _, ref := range [][2]string{{"Deployment", "apexload-controller"}, {"StatefulSet", "apexload-generator"}} {
		annotations := podAnnotations(rawManifest(t, docs, ref[0], ref[1]))
		if annotations[key] != "2026-12-22" {
			t.Errorf("%s/%s pod annotation %s = %v", ref[0], ref[1], key, annotations[key])
		}
	}
	// The Java runner opt-out annotation must survive beside the new one.
	if got := podAnnotations(rawManifest(t, docs, "StatefulSet", "apexload-generator"))["azure.workload.identity/skip-containers"]; got != "java-vuser-runner" {
		t.Errorf("generator lost the workload-identity skip annotation: %v", got)
	}
	for _, ref := range [][2]string{{"Deployment", "apexload-controller"}, {"StatefulSet", "apexload-generator"}} {
		if _, ok := podAnnotations(rawManifest(t, render(""), ref[0], ref[1]))[key]; ok {
			t.Errorf("%s/%s carries %s without a revision", ref[0], ref[1], key)
		}
	}
	args := append(customerNetBaseHelmArgs(), "--set-string", "trustedCA.revision=2026-12-22")
	if out, err := exec.Command(helm, args...).CombinedOutput(); err == nil || !strings.Contains(string(out), "trustedCA.revision requires trustedCA.configMap") {
		t.Fatalf("a revision without a ConfigMap must be refused, err=%v:\n%s", err, out)
	}
}

// The HA overlays need the shared import-assets share behind a Private
// Endpoint; the built-in azurefile-csi class provisions a public account.
func TestAzureFilePrivateEndpointComponentRepointsSharedClaim(t *testing.T) {
	kubectl, err := exec.LookPath("kubectl")
	if err != nil {
		t.Skip("kubectl is required")
	}
	for _, base := range []string{"aks-ha", "aks-scaleout"} {
		t.Run(base, func(t *testing.T) {
			overlayDir, err := os.MkdirTemp(".", ".tmp-topology-test-*")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(overlayDir) })
			overlay := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../" + base + "\ncomponents:\n  - ../components/azurefile-private-endpoint\n"
			if err := os.WriteFile(filepath.Join(overlayDir, "kustomization.yaml"), []byte(overlay), 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command(kubectl, "kustomize", overlayDir).CombinedOutput()
			if err != nil {
				t.Fatalf("kubectl kustomize: %v\n%s", err, out)
			}
			docs := rawManifests(t, out)
			class := rawManifest(t, docs, "StorageClass", "apexload-azurefile-private")
			params, _ := class["parameters"].(map[string]any)
			if class["provisioner"] != "file.csi.azure.com" || params["networkEndpointType"] != "privateEndpoint" {
				t.Fatalf("unexpected StorageClass: provisioner=%v parameters=%v", class["provisioner"], params)
			}
			// nobrl keeps flock() local to one node; the controllers lock
			// files on this share across nodes.
			options, _ := class["mountOptions"].([]any)
			for _, option := range options {
				if option == "nobrl" {
					t.Fatal("StorageClass must not mount with nobrl")
				}
			}
			claim := rawManifest(t, docs, "PersistentVolumeClaim", "apexload-controller-import-assets")
			spec, _ := claim["spec"].(map[string]any)
			if spec["storageClassName"] != "apexload-azurefile-private" {
				t.Fatalf("import-assets claim storageClassName = %v", spec["storageClassName"])
			}
			modes, _ := spec["accessModes"].([]any)
			if len(modes) != 1 || modes[0] != "ReadWriteMany" {
				t.Fatalf("import-assets claim accessModes = %v, want ReadWriteMany", modes)
			}
		})
	}
}
