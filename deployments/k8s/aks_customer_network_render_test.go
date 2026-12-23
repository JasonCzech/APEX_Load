package k8s_test

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type customerNetDoc struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name        string            `yaml:"name"`
		Namespace   string            `yaml:"namespace"`
		Labels      map[string]string `yaml:"labels"`
		Annotations map[string]string `yaml:"annotations"`
	} `yaml:"metadata"`
	ImagePullSecrets []struct {
		Name string `yaml:"name"`
	} `yaml:"imagePullSecrets"`
	Spec struct {
		Type                  string   `yaml:"type"`
		ExternalTrafficPolicy string   `yaml:"externalTrafficPolicy"`
		LoadBalancerIP        string   `yaml:"loadBalancerIP"`
		SourceRanges          []string `yaml:"loadBalancerSourceRanges"`
		IngressClassName      string   `yaml:"ingressClassName"`
		Ports                 []struct {
			Name string `yaml:"name"`
			Port int    `yaml:"port"`
		} `yaml:"ports"`
		Ingress []struct {
			From []struct {
				NamespaceSelector *struct {
					MatchLabels map[string]string `yaml:"matchLabels"`
				} `yaml:"namespaceSelector"`
				PodSelector *struct {
					MatchLabels map[string]string `yaml:"matchLabels"`
				} `yaml:"podSelector"`
				IPBlock *struct {
					CIDR   string   `yaml:"cidr"`
					Except []string `yaml:"except"`
				} `yaml:"ipBlock"`
			} `yaml:"from"`
			Ports []struct {
				Protocol string `yaml:"protocol"`
				Port     int    `yaml:"port"`
			} `yaml:"ports"`
		} `yaml:"ingress"`
		Template struct {
			Spec struct {
				ImagePullSecrets []struct {
					Name string `yaml:"name"`
				} `yaml:"imagePullSecrets"`
				Containers []struct {
					Name string `yaml:"name"`
					Env  []struct {
						Name  string `yaml:"name"`
						Value string `yaml:"value"`
					} `yaml:"env"`
					VolumeMounts []struct {
						Name      string `yaml:"name"`
						MountPath string `yaml:"mountPath"`
						ReadOnly  bool   `yaml:"readOnly"`
					} `yaml:"volumeMounts"`
				} `yaml:"containers"`
				Volumes []struct {
					Name      string `yaml:"name"`
					ConfigMap *struct {
						Name        string `yaml:"name"`
						DefaultMode *int   `yaml:"defaultMode"`
						Items       []struct {
							Key  string `yaml:"key"`
							Path string `yaml:"path"`
						} `yaml:"items"`
					} `yaml:"configMap"`
				} `yaml:"volumes"`
			} `yaml:"spec"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

func decodeCustomerNetDocs(t *testing.T, raw []byte) []customerNetDoc {
	t.Helper()
	var docs []customerNetDoc
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var doc customerNetDoc
		if err := dec.Decode(&doc); err == io.EOF {
			return docs
		} else if err != nil {
			t.Fatalf("decode YAML: %v", err)
		}
		if doc.Kind != "" {
			docs = append(docs, doc)
		}
	}
}

func findCustomerNetDoc(t *testing.T, docs []customerNetDoc, kind, name string) (customerNetDoc, bool) {
	t.Helper()
	for _, doc := range docs {
		if doc.Kind == kind && doc.Metadata.Name == name {
			return doc, true
		}
	}
	return customerNetDoc{}, false
}

func mustCustomerNetDoc(t *testing.T, docs []customerNetDoc, kind, name string) customerNetDoc {
	t.Helper()
	doc, ok := findCustomerNetDoc(t, docs, kind, name)
	if !ok {
		t.Fatalf("missing %s/%s", kind, name)
	}
	return doc
}

func mustDocEnvMap(t *testing.T, doc customerNetDoc, containerName string) map[string]string {
	t.Helper()
	for _, c := range doc.Spec.Template.Spec.Containers {
		if c.Name != containerName {
			continue
		}
		out := map[string]string{}
		for _, e := range c.Env {
			out[e.Name] = e.Value
		}
		return out
	}
	t.Fatalf("missing container %q in %s/%s", containerName, doc.Kind, doc.Metadata.Name)
	return nil
}

func assertNoSidecarProxyOrCA(t *testing.T, gen customerNetDoc) {
	t.Helper()
	sidecarEnv := mustDocEnvMap(t, gen, "java-vuser-runner")
	for _, k := range []string{
		"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy",
		"APEXLOAD_INTEGRATION_PROXY", "APEXLOAD_HTTP_PROXY_MODE_DEFAULT",
		"SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
	} {
		if _, present := sidecarEnv[k]; present {
			t.Fatalf("java-vuser-runner sidecar unexpectedly inherited %s: %#v", k, sidecarEnv)
		}
	}
	for _, c := range gen.Spec.Template.Spec.Containers {
		if c.Name == "java-vuser-runner" {
			for _, m := range c.VolumeMounts {
				if m.Name == "extra-ca" {
					t.Fatalf("java-vuser-runner sidecar mounted extra-ca: %#v", c.VolumeMounts)
				}
			}
		}
	}
}

func customerNetBaseHelmArgs() []string {
	return []string{
		"template", "customer", "../helm/apexload",
		"--namespace", "apexload",
		"--set", "image.registry=artifactory.example.internal/apexload",
		"--set", "dataPlatform.azureStorageAccount=apexloadprodacct",
		"--set", "dataPlatform.keyVaultUrl=https://apexload-prod.vault.azure.net",
		"--set", "workloadIdentity.controllerClientId=00000000-0000-0000-0000-000000000001",
		"--set", "workloadIdentity.generatorClientId=00000000-0000-0000-0000-000000000002",
		"--set", "ingress.host=apexload.example.internal",
	}
}

func TestHelmCustomerNetworkOptionsRender(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is required")
	}

	t.Run("pull secrets, trusted CA, proxy decoupling, kube-system podSelector, javaVuser", func(t *testing.T) {
		args := append(customerNetBaseHelmArgs(),
			"--set-json", `image.pullSecrets=["jfrog-pull",{"name":"jfrog-pull"},{"name":"backup-pull"}]`,
			"--set", "trustedCA.configMap=corp-ca",
			"--set", "trustedCA.key=root-bundle.pem",
			"--set", "proxy.httpProxy=http://proxy.corp.internal:3128",
			"--set", "proxy.httpsProxy=http://proxy.corp.internal:3128",
			"--set-string", `proxy.noProxy=localhost\,127.0.0.1\,.svc.cluster.local`,
			"--set", "proxy.httpEngineDefaultMode=none",
			"--set", "proxy.integrationProxy=env",
			"--set", "proxy.generatorEnabled=false",
			"--set", "javaVuser.enabled=true",
			"--set", "networkPolicy.ingressNamespace=kube-system",
			"--set", "networkPolicy.ingressPodLabels.app\\.kubernetes\\.io/name=ingress-nginx",
			"--set", "networkPolicy.ingressPodLabels.app\\.kubernetes\\.io/component=controller",
		)
		out, err := exec.Command(helm, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		docs := decodeCustomerNetDocs(t, out)
		wantSecrets := []string{"jfrog-pull", "backup-pull"}
		for _, saName := range []string{"apexload-controller", "apexload-generator"} {
			sa := mustCustomerNetDoc(t, docs, "ServiceAccount", saName)
			var got []string
			for _, s := range sa.ImagePullSecrets {
				got = append(got, s.Name)
			}
			if !reflect.DeepEqual(got, wantSecrets) {
				t.Fatalf("ServiceAccount/%s imagePullSecrets = %v, want %v", saName, got, wantSecrets)
			}
		}
		ctrl := mustCustomerNetDoc(t, docs, "Deployment", "apexload-controller")
		gen := mustCustomerNetDoc(t, docs, "StatefulSet", "apexload-generator")
		for _, tc := range []struct {
			name string
			doc  customerNetDoc
		}{
			{"controller", ctrl},
			{"generator", gen},
		} {
			var got []string
			for _, s := range tc.doc.Spec.Template.Spec.ImagePullSecrets {
				got = append(got, s.Name)
			}
			if !reflect.DeepEqual(got, wantSecrets) {
				t.Fatalf("%s pod imagePullSecrets = %v, want %v", tc.name, got, wantSecrets)
			}
			foundVol := false
			for _, v := range tc.doc.Spec.Template.Spec.Volumes {
				if v.Name == "extra-ca" && v.ConfigMap != nil && v.ConfigMap.Name == "corp-ca" &&
					v.ConfigMap.DefaultMode != nil && *v.ConfigMap.DefaultMode == 292 &&
					len(v.ConfigMap.Items) == 1 && v.ConfigMap.Items[0].Key == "root-bundle.pem" && v.ConfigMap.Items[0].Path == "root-bundle.pem" {
					foundVol = true
				}
			}
			if !foundVol {
				t.Fatalf("%s missing extra-ca ConfigMap volume with defaultMode 0444", tc.name)
			}
			foundMount := false
			for _, c := range tc.doc.Spec.Template.Spec.Containers {
				if c.Name != tc.name {
					continue
				}
				for _, m := range c.VolumeMounts {
					if m.Name == "extra-ca" && m.MountPath == "/etc/apexload/extra-ca" && m.ReadOnly {
						foundMount = true
					}
				}
			}
			if !foundMount {
				t.Fatalf("%s missing read-only extra-ca volumeMount", tc.name)
			}
			env := mustDocEnvMap(t, tc.doc, tc.name)
			if env["SSL_CERT_DIR"] != "/etc/ssl/certs:/etc/apexload/extra-ca" {
				t.Fatalf("%s SSL_CERT_DIR = %q", tc.name, env["SSL_CERT_DIR"])
			}
			if env["NODE_EXTRA_CA_CERTS"] != "/etc/apexload/extra-ca/root-bundle.pem" {
				t.Fatalf("%s NODE_EXTRA_CA_CERTS = %q", tc.name, env["NODE_EXTRA_CA_CERTS"])
			}
		}
		ctrlEnv := mustDocEnvMap(t, ctrl, "controller")
		if ctrlEnv["HTTPS_PROXY"] != "http://proxy.corp.internal:3128" || ctrlEnv["https_proxy"] != "http://proxy.corp.internal:3128" ||
			ctrlEnv["HTTP_PROXY"] != "http://proxy.corp.internal:3128" || ctrlEnv["http_proxy"] != "http://proxy.corp.internal:3128" ||
			ctrlEnv["NO_PROXY"] != "localhost,127.0.0.1,.svc.cluster.local" || ctrlEnv["no_proxy"] != "localhost,127.0.0.1,.svc.cluster.local" ||
			ctrlEnv["APEXLOAD_INTEGRATION_PROXY"] != "env" || ctrlEnv["APEXLOAD_HTTP_PROXY_MODE_DEFAULT"] != "none" {
			t.Fatalf("controller proxy env unexpected: %#v", ctrlEnv)
		}
		genEnv := mustDocEnvMap(t, gen, "generator")
		for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy"} {
			if _, ok := genEnv[k]; ok {
				t.Fatalf("generator unexpectedly received %s with generatorEnabled=false", k)
			}
		}
		if genEnv["APEXLOAD_HTTP_PROXY_MODE_DEFAULT"] != "none" {
			t.Fatalf("explicit httpEngineDefaultMode=none must still render when generatorEnabled=false, got %q", genEnv["APEXLOAD_HTTP_PROXY_MODE_DEFAULT"])
		}
		assertNoSidecarProxyOrCA(t, gen)
		for _, c := range gen.Spec.Template.Spec.Containers {
			if c.Name == "generator" {
				foundMount := false
				for _, m := range c.VolumeMounts {
					if m.Name == "extra-ca" && m.MountPath == "/etc/apexload/extra-ca" && m.ReadOnly {
						foundMount = true
					}
				}
				if !foundMount {
					t.Fatalf("generator container missing read-only extra-ca volumeMount")
				}
			}
		}
		np := mustCustomerNetDoc(t, docs, "NetworkPolicy", "apexload-controller-ingress")
		if len(np.Spec.Ingress) != 1 || len(np.Spec.Ingress[0].From) != 1 {
			t.Fatalf("expected single ANDed from peer, got %#v", np.Spec.Ingress)
		}
		peer := np.Spec.Ingress[0].From[0]
		if peer.NamespaceSelector == nil || peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" {
			t.Fatalf("missing kube-system namespaceSelector: %#v", peer)
		}
		if peer.PodSelector == nil || peer.PodSelector.MatchLabels["app.kubernetes.io/name"] != "ingress-nginx" ||
			peer.PodSelector.MatchLabels["app.kubernetes.io/component"] != "controller" {
			t.Fatalf("podSelector must live on the same from peer as namespaceSelector: %#v", peer)
		}
	})

	t.Run("internal LoadBalancer splits metrics Service and allows ipBlock with ingress disabled", func(t *testing.T) {
		args := []string{
			"template", "extnginx", "../helm/apexload",
			"--namespace", "apexload",
			"--set", "image.registry=artifactory.example.internal/apexload",
			"--set", "dataPlatform.azureStorageAccount=apexloadprodacct",
			"--set", "dataPlatform.keyVaultUrl=https://apexload-prod.vault.azure.net",
			"--set", "workloadIdentity.controllerClientId=00000000-0000-0000-0000-000000000001",
			"--set", "workloadIdentity.generatorClientId=00000000-0000-0000-0000-000000000002",
			"--set", "ingress.enabled=false",
			"--set", "controller.publicURL=https://apexload.corp.internal",
			"--set", "controller.service.type=LoadBalancer",
			"--set", "controller.service.externalTrafficPolicy=Local",
			"--set", "controller.service.loadBalancerIP=10.42.0.50",
			"--set-string", "controller.service.annotations.service\\.beta\\.kubernetes\\.io/azure-load-balancer-internal=true",
			"--set", "networkPolicy.ingressNamespace=",
			"--set-json", `networkPolicy.ingressFrom=[{"cidr":"10.42.100.0/24","except":["10.42.100.250/32"]}]`,
		}
		out, err := exec.Command(helm, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template: %v\n%s", err, out)
		}
		docs := decodeCustomerNetDocs(t, out)
		if _, ok := findCustomerNetDoc(t, docs, "Ingress", "apexload-controller"); ok {
			t.Fatal("Ingress must not render when ingress.enabled=false")
		}
		svc := mustCustomerNetDoc(t, docs, "Service", "apexload-controller")
		if svc.Spec.Type != "LoadBalancer" || svc.Spec.ExternalTrafficPolicy != "Local" || svc.Spec.LoadBalancerIP != "10.42.0.50" {
			t.Fatalf("unexpected controller Service spec: %#v", svc.Spec)
		}
		if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 8080 {
			t.Fatalf("LoadBalancer Service must expose only 8080, got %#v", svc.Spec.Ports)
		}
		metricsSvc := mustCustomerNetDoc(t, docs, "Service", "apexload-controller-metrics")
		if metricsSvc.Spec.Type != "ClusterIP" || len(metricsSvc.Spec.Ports) != 1 || metricsSvc.Spec.Ports[0].Port != 9091 {
			t.Fatalf("unexpected metrics Service: %#v", metricsSvc)
		}
		np := mustCustomerNetDoc(t, docs, "NetworkPolicy", "apexload-controller-ingress")
		if len(np.Spec.Ingress) != 1 || len(np.Spec.Ingress[0].From) != 1 || np.Spec.Ingress[0].From[0].IPBlock == nil {
			t.Fatalf("expected single ipBlock peer, got %#v", np.Spec.Ingress)
		}
		if got := np.Spec.Ingress[0].From[0].IPBlock; got.CIDR != "10.42.100.0/24" || !reflect.DeepEqual(got.Except, []string{"10.42.100.250/32"}) {
			t.Fatalf("unexpected ipBlock: %#v", got)
		}
	})

	t.Run("examples/aks-egress-locked.yaml lints and renders", func(t *testing.T) {
		example := filepath.Join("..", "helm", "apexload", "examples", "aks-egress-locked.yaml")
		if out, err := exec.Command(helm, "lint", "../helm/apexload", "-f", example).CombinedOutput(); err != nil {
			t.Fatalf("helm lint example: %v\n%s", err, out)
		}
		out, err := exec.Command(helm, "template", "locked", "../helm/apexload", "--namespace", "apexload", "-f", example).CombinedOutput()
		if err != nil {
			t.Fatalf("helm template example: %v\n%s", err, out)
		}
		docs := decodeCustomerNetDocs(t, out)
		if _, ok := findCustomerNetDoc(t, docs, "NetworkPolicy", "apexload-controller-egress"); !ok {
			t.Fatal("example must render apexload-controller-egress")
		}
		var ctrlEgressRaw map[string]any
		dec := yaml.NewDecoder(bytes.NewReader(out))
		for {
			var doc map[string]any
			if err := dec.Decode(&doc); err != nil {
				if err == io.EOF {
					break
				}
				t.Fatalf("decode raw YAML: %v", err)
			}
			if doc["kind"] == "NetworkPolicy" {
				if meta, ok := doc["metadata"].(map[string]any); ok && meta["name"] == "apexload-controller-egress" {
					ctrlEgressRaw = doc
					break
				}
			}
		}
		var foundAPIServerRule bool
		if spec, ok := ctrlEgressRaw["spec"].(map[string]any); ok {
			if egressRules, ok := spec["egress"].([]any); ok {
				for _, item := range egressRules {
					rule, ok := item.(map[string]any)
					if !ok {
						continue
					}
					hasCIDR := false
					if tos, ok := rule["to"].([]any); ok {
						for _, toItem := range tos {
							if toMap, ok := toItem.(map[string]any); ok {
								if ipBlock, ok := toMap["ipBlock"].(map[string]any); ok && ipBlock["cidr"] == "10.42.9.0/24" {
									hasCIDR = true
								}
							}
						}
					}
					if !hasCIDR {
						continue
					}
					if ports, ok := rule["ports"].([]any); ok {
						for _, pItem := range ports {
							if pMap, ok := pItem.(map[string]any); ok && pMap["protocol"] == "TCP" && pMap["port"] == 443 {
								foundAPIServerRule = true
							}
						}
					}
				}
			}
		}
		if !foundAPIServerRule {
			rawBytes, _ := yaml.Marshal(ctrlEgressRaw)
			t.Fatalf("apexload-controller-egress must pair 10.42.9.0/24 with TCP port 443, got:\n%s", rawBytes)
		}
		if _, ok := findCustomerNetDoc(t, docs, "NetworkPolicy", "apexload-generator-egress"); !ok {
			t.Fatal("example must render apexload-generator-egress")
		}
		if strings.Contains(string(out), "0.0.0.0/0") || strings.Contains(string(out), "::/0") {
			t.Fatal("examples/aks-egress-locked.yaml must not allow 0.0.0.0/0 or ::/0 egress")
		}
	})

	t.Run("skip-schema-validation treats null proxy toggles as true and rejects non-bool", func(t *testing.T) {
		args := append(customerNetBaseHelmArgs(),
			"--skip-schema-validation",
			"--set", "proxy.httpProxy=http://proxy.corp.example:3128",
			"--set-json", `proxy.noProxy="localhost,127.0.0.1"`,
			"--set-json", "proxy.controllerEnabled=null",
			"--set-json", "proxy.generatorEnabled=null",
		)
		out, err := exec.Command(helm, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("null proxy toggles must default to true under --skip-schema-validation: %v\n%s", err, out)
		}
		nullDocs := decodeCustomerNetDocs(t, out)
		nullCtrl := mustCustomerNetDoc(t, nullDocs, "Deployment", "apexload-controller")
		nullGen := mustCustomerNetDoc(t, nullDocs, "StatefulSet", "apexload-generator")
		if got := mustDocEnvMap(t, nullCtrl, "controller")["HTTP_PROXY"]; got != "http://proxy.corp.example:3128" {
			t.Fatalf("expected HTTP_PROXY on controller with null toggle, got %q", got)
		}
		if got := mustDocEnvMap(t, nullGen, "generator")["HTTP_PROXY"]; got != "http://proxy.corp.example:3128" {
			t.Fatalf("expected HTTP_PROXY on generator with null toggle, got %q", got)
		}
		ctrlOffArgs := append(customerNetBaseHelmArgs(),
			"--skip-schema-validation",
			"--set", "proxy.httpProxy=http://proxy.corp.example:3128",
			"--set", "proxy.httpsProxy=http://proxy.corp.example:3128",
			"--set-json", `proxy.noProxy="localhost,127.0.0.1"`,
			"--set", "proxy.integrationProxy=off",
			"--set-json", "proxy.controllerEnabled=false",
			"--set-json", "proxy.generatorEnabled=true",
		)
		ctrlOffOut, err := exec.Command(helm, ctrlOffArgs...).CombinedOutput()
		if err != nil {
			t.Fatalf("controllerEnabled=false generatorEnabled=true failed: %v\n%s", err, ctrlOffOut)
		}
		ctrlOffDocs := decodeCustomerNetDocs(t, ctrlOffOut)
		ctrlOff := mustCustomerNetDoc(t, ctrlOffDocs, "Deployment", "apexload-controller")
		genOn := mustCustomerNetDoc(t, ctrlOffDocs, "StatefulSet", "apexload-generator")
		ctrlOffEnv := mustDocEnvMap(t, ctrlOff, "controller")
		for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy"} {
			if _, present := ctrlOffEnv[k]; present {
				t.Fatalf("controller unexpectedly received %s with controllerEnabled=false", k)
			}
		}
		if ctrlOffEnv["APEXLOAD_INTEGRATION_PROXY"] != "off" {
			t.Fatalf("expected APEXLOAD_INTEGRATION_PROXY=off when controllerEnabled=false, got %q", ctrlOffEnv["APEXLOAD_INTEGRATION_PROXY"])
		}
		genOnEnv := mustDocEnvMap(t, genOn, "generator")
		if genOnEnv["HTTP_PROXY"] != "http://proxy.corp.example:3128" || genOnEnv["http_proxy"] != "http://proxy.corp.example:3128" ||
			genOnEnv["HTTPS_PROXY"] != "http://proxy.corp.example:3128" || genOnEnv["https_proxy"] != "http://proxy.corp.example:3128" ||
			genOnEnv["NO_PROXY"] != "localhost,127.0.0.1" || genOnEnv["no_proxy"] != "localhost,127.0.0.1" {
			t.Fatalf("expected all 6 proxy env vars on generator when generatorEnabled=true, got %#v", genOnEnv)
		}
		if _, leaked := genOnEnv["APEXLOAD_INTEGRATION_PROXY"]; leaked {
			t.Fatalf("generator must not receive APEXLOAD_INTEGRATION_PROXY: %#v", genOnEnv)
		}
		for _, mode := range []string{"env", "env-strict"} {
			out, err := exec.Command(helm, append(customerNetBaseHelmArgs(), "--set", "proxy.integrationProxy="+mode)...).CombinedOutput()
			if err != nil {
				t.Fatalf("proxy.integrationProxy=%s must render with schema validation on: %v\n%s", mode, err, out)
			}
			ctrl := mustCustomerNetDoc(t, decodeCustomerNetDocs(t, out), "Deployment", "apexload-controller")
			if got := mustDocEnvMap(t, ctrl, "controller")["APEXLOAD_INTEGRATION_PROXY"]; got != mode {
				t.Fatalf("controller APEXLOAD_INTEGRATION_PROXY = %q, want %q", got, mode)
			}
		}
		for _, tc := range []struct{ flag, want string }{
			{`proxy.controllerEnabled="no"`, "proxy.controllerEnabled must be a boolean"},
			{`proxy.generatorEnabled="no"`, "proxy.generatorEnabled must be a boolean"},
		} {
			badArgs := append(customerNetBaseHelmArgs(),
				"--skip-schema-validation",
				"--set", "proxy.httpProxy=http://proxy.corp.example:3128",
				"--set-json", `proxy.noProxy="localhost,127.0.0.1"`,
				"--set-json", tc.flag,
			)
			badOut, err := exec.Command(helm, badArgs...).CombinedOutput()
			if err == nil || !strings.Contains(string(badOut), tc.want) {
				t.Fatalf("expected %s to fail containing %q, err=%v out:\n%s", tc.flag, tc.want, err, badOut)
			}
		}
	})

	t.Run("skip-schema-validation still rejects ingress disabled without publicURL", func(t *testing.T) {
		args := append(customerNetBaseHelmArgs(), "--skip-schema-validation", "--set", "ingress.enabled=false", "--set", "controller.publicURL=")
		if out, err := exec.Command(helm, args...).CombinedOutput(); err == nil {
			t.Fatalf("expected failure with --skip-schema-validation, got:\n%s", out)
		}
	})

	t.Run("accepts IPv6 literals for proxy and publicURL", func(t *testing.T) {
		args := append(customerNetBaseHelmArgs(),
			"--set", "proxy.httpProxy=http://[::1]:3128",
			"--set", "proxy.httpsProxy=https://[::1]:3129",
			"--set-json", `proxy.noProxy="localhost,127.0.0.1,::1"`,
			"--set", "controller.publicURL=https://[::1]:8443",
		)
		if out, err := exec.Command(helm, args...).CombinedOutput(); err != nil {
			t.Fatalf("IPv6 URLs rejected: %v\n%s", err, out)
		}
	})

	t.Run("rejects invalid customer network values", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args []string
		}{
			{"path traversal CA key", []string{"--set", "trustedCA.configMap=corp-ca", "--set", "trustedCA.key=../secret"}},
			{"dotdot CA key", []string{"--set", "trustedCA.configMap=corp-ca", "--set", "trustedCA.key=.."}},
			{"dotdot-prefixed CA key", []string{"--set", "trustedCA.configMap=corp-ca", "--set", "trustedCA.key=..data"}},
			{"proxy URL with credentials", []string{"--set", "proxy.httpsProxy=http://user:pass@proxy.corp.internal:3128"}},
			{"proxy URL with control char", []string{"--set", "proxy.httpProxy=http://proxy.corp.internal:3128\x07"}},
			{"proxy URL double scheme", []string{"--set", "proxy.httpProxy=http://http://proxy.corp.internal:3128"}},
			{"proxy URL query string", []string{"--set", "proxy.httpProxy=http://proxy.corp.internal:3128?api_key=secret"}},
			{"proxy URL fragment", []string{"--set", "proxy.httpProxy=http://proxy.corp.internal:3128#frag"}},
			{"proxy URL empty host", []string{"--set", "proxy.httpProxy=http://:3128"}},
			{"proxy URL port out of range", []string{"--set", "proxy.httpProxy=http://proxy.corp.internal:65536"}},
			{"proxy URL backslash", []string{"--set-json", `proxy.httpProxy="http://proxy.corp.internal\\evil"`}},
			{"proxy URL empty DNS label", []string{"--set", "proxy.httpProxy=http://proxy..corp:3128"}},
			{"proxy URL trailing hyphen label", []string{"--set", "proxy.httpProxy=http://proxy-.corp:3128"}},
			{"proxy URL malformed IPv6 triple colon", []string{"--set", "proxy.httpProxy=http://[:::]:3128"}},
			{"proxy URL malformed IPv6 dots", []string{"--set", "proxy.httpProxy=http://[...]:3128"}},
			{"publicURL malformed IPv6 digits", []string{"--set", "controller.publicURL=https://[999.999.999.999]"}},
			{"publicURL with credentials", []string{"--set", "controller.publicURL=https://user:pass@apexload.corp.internal"}},
			{"publicURL double scheme via ingress.host", []string{"--set", "ingress.host=https://apexload.corp.internal", "--set", "controller.publicURL="}},
			{"publicURL query string", []string{"--set", "controller.publicURL=https://apexload.corp.internal?token=secret"}},
			{"publicURL empty host", []string{"--set", "controller.publicURL=https://:8080"}},
			{"ingress disabled without publicURL even when ingress.host set", []string{"--set", "ingress.enabled=false", "--set", "controller.publicURL="}},
			{"kube-system without ingressPodLabels", []string{"--set", "networkPolicy.ingressNamespace=kube-system"}},
			{"ClusterIP externalTrafficPolicy", []string{"--set", "controller.service.externalTrafficPolicy=Local"}},
			{"NodePort loadBalancerIP", []string{"--set", "controller.service.type=NodePort", "--set", "controller.service.loadBalancerIP=10.0.0.5"}},
			{"empty ingressNamespace and ingressFrom", []string{"--set", "networkPolicy.ingressNamespace="}},
			{"ingressPodLabels without ingressNamespace", []string{"--set", "networkPolicy.ingressNamespace=", "--set", "networkPolicy.ingressPodLabels.app=nginx", "--set-json", `networkPolicy.ingressFrom=[{"cidr":"10.0.0.0/8"}]`}},
			{"invalid proxy mode", []string{"--set", "proxy.httpEngineDefaultMode=auto"}},
			{"invalid integration proxy", []string{"--set", "proxy.integrationProxy=true"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				args := append(customerNetBaseHelmArgs(), tc.args...)
				if out, err := exec.Command(helm, args...).CombinedOutput(); err == nil {
					t.Fatalf("expected failure for %s, got output:\n%s", tc.name, out)
				}
			})
		}
	})
}

func TestKustomizeCustomerNetworkComponentsRender(t *testing.T) {
	kubectl, err := exec.LookPath("kubectl")
	if err != nil {
		t.Skip("kubectl is required")
	}
	baseOut, err := exec.Command(kubectl, "kustomize", "aks").CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl kustomize aks: %v\n%s", err, baseOut)
	}
	placeholderRE := regexp.MustCompile(`\$\{[A-Za-z0-9_]+\}`)
	scaleOutBaseOut, err := exec.Command(kubectl, "kustomize", "aks-scaleout").CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl kustomize aks-scaleout baseline: %v\n%s", err, scaleOutBaseOut)
	}
	countTokens := func(b []byte) (map[string]int, int) {
		tokens := map[string]int{}
		for _, tok := range placeholderRE.FindAllString(string(b), -1) {
			tokens[tok]++
		}
		cm := strings.Count(strings.ToLower(string(b)), "change-me") + strings.Count(strings.ToLower(string(b)), "changeme")
		return tokens, cm
	}
	assertNoNewPlaceholdersAgainst := func(t *testing.T, label string, base, out []byte) {
		t.Helper()
		bTokens, bCM := countTokens(base)
		gTokens, gCM := countTokens(out)
		for tok, n := range gTokens {
			if n > bTokens[tok] {
				t.Fatalf("%s introduced placeholder %s (got %d, base %d)", label, tok, n, bTokens[tok])
			}
		}
		if gCM > bCM {
			t.Fatalf("%s introduced CHANGE-ME marker (got %d, base %d)", label, gCM, bCM)
		}
	}
	assertNoNewPlaceholders := func(t *testing.T, label string, out []byte) {
		t.Helper()
		assertNoNewPlaceholdersAgainst(t, label, baseOut, out)
	}

	for _, component := range []string{
		"image-pull-secrets",
		"trusted-ca",
		"proxy",
		"ingress-class",
		"ingress-external-nginx",
	} {
		t.Run(component, func(t *testing.T) {
			overlayDir, err := os.MkdirTemp(".", ".tmp-component-test-*")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(overlayDir) })
			overlay := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../aks\ncomponents:\n  - ../components/" + component + "\n"
			if err := os.WriteFile(filepath.Join(overlayDir, "kustomization.yaml"), []byte(overlay), 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command(kubectl, "kustomize", overlayDir).CombinedOutput()
			if err != nil {
				t.Fatalf("kubectl kustomize %s: %v\n%s", component, err, out)
			}
			docs := decodeCustomerNetDocs(t, out)
			switch component {
			case "image-pull-secrets":
				for _, saName := range []string{"apexload-controller", "apexload-generator"} {
					sa := mustCustomerNetDoc(t, docs, "ServiceAccount", saName)
					if len(sa.ImagePullSecrets) != 1 || sa.ImagePullSecrets[0].Name != "apexload-registry-pull" {
						t.Fatalf("ServiceAccount/%s pull secrets = %#v", saName, sa.ImagePullSecrets)
					}
				}
				for _, tc := range []struct{ kind, name string }{{"Deployment", "apexload-controller"}, {"StatefulSet", "apexload-generator"}} {
					doc := mustCustomerNetDoc(t, docs, tc.kind, tc.name)
					if len(doc.Spec.Template.Spec.ImagePullSecrets) != 1 || doc.Spec.Template.Spec.ImagePullSecrets[0].Name != "apexload-registry-pull" {
						t.Fatalf("%s/%s pull secrets = %#v", tc.kind, tc.name, doc.Spec.Template.Spec.ImagePullSecrets)
					}
				}
			case "trusted-ca":
				for _, tc := range []struct{ kind, name, container string }{
					{"Deployment", "apexload-controller", "controller"},
					{"StatefulSet", "apexload-generator", "generator"},
				} {
					doc := mustCustomerNetDoc(t, docs, tc.kind, tc.name)
					env := mustDocEnvMap(t, doc, tc.container)
					if env["SSL_CERT_DIR"] != "/etc/ssl/certs:/etc/apexload/extra-ca" || env["NODE_EXTRA_CA_CERTS"] != "/etc/apexload/extra-ca/ca.crt" {
						t.Fatalf("%s/%s missing CA env: %#v", tc.kind, tc.name, env)
					}
					foundVol, foundMount := false, false
					for _, v := range doc.Spec.Template.Spec.Volumes {
						if v.Name == "extra-ca" && v.ConfigMap != nil && v.ConfigMap.Name == "apexload-extra-ca" {
							foundVol = true
						}
					}
					for _, c := range doc.Spec.Template.Spec.Containers {
						if c.Name != tc.container {
							continue
						}
						for _, m := range c.VolumeMounts {
							if m.Name == "extra-ca" && m.MountPath == "/etc/apexload/extra-ca" && m.ReadOnly {
								foundMount = true
							}
						}
					}
					if !foundVol || !foundMount {
						t.Fatalf("%s/%s missing extra-ca volume (%v) or mount (%v)", tc.kind, tc.name, foundVol, foundMount)
					}
				}
			case "proxy":
				for _, tc := range []struct{ kind, name, container string }{
					{"Deployment", "apexload-controller", "controller"},
					{"StatefulSet", "apexload-generator", "generator"},
				} {
					doc := mustCustomerNetDoc(t, docs, tc.kind, tc.name)
					env := mustDocEnvMap(t, doc, tc.container)
					for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "APEXLOAD_HTTP_PROXY_MODE_DEFAULT"} {
						if env[k] == "" {
							t.Fatalf("%s/%s missing %s: %#v", tc.kind, tc.name, k, env)
						}
					}
					if tc.container == "controller" && env["APEXLOAD_INTEGRATION_PROXY"] != "env" {
						t.Fatalf("missing APEXLOAD_INTEGRATION_PROXY=env on controller")
					}
				}
			case "ingress-class":
				ing := mustCustomerNetDoc(t, docs, "Ingress", "apexload-controller")
				if ing.Spec.IngressClassName != "nginx" {
					t.Fatalf("ingressClassName = %q", ing.Spec.IngressClassName)
				}
				np := mustCustomerNetDoc(t, docs, "NetworkPolicy", "apexload-controller-ingress")
				peer := np.Spec.Ingress[0].From[0]
				if peer.NamespaceSelector == nil || peer.PodSelector == nil ||
					peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "kube-system" {
					t.Fatalf("expected combined kube-system + podSelector peer, got %#v", peer)
				}
			case "ingress-external-nginx":
				if _, ok := findCustomerNetDoc(t, docs, "Ingress", "apexload-controller"); ok {
					t.Fatal("Ingress must be deleted")
				}
				svc := mustCustomerNetDoc(t, docs, "Service", "apexload-controller")
				if svc.Spec.Type != "LoadBalancer" || len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 8080 {
					t.Fatalf("unexpected controller LB Service: %#v", svc)
				}
				metricsSvc := mustCustomerNetDoc(t, docs, "Service", "apexload-controller-metrics")
				if metricsSvc.Spec.Type != "ClusterIP" || len(metricsSvc.Spec.Ports) != 1 || metricsSvc.Spec.Ports[0].Port != 9091 {
					t.Fatalf("unexpected metrics Service: %#v", metricsSvc)
				}
				np := mustCustomerNetDoc(t, docs, "NetworkPolicy", "apexload-controller-ingress")
				if len(np.Spec.Ingress[0].From) != 1 || np.Spec.Ingress[0].From[0].IPBlock == nil {
					t.Fatalf("expected ipBlock allow, got %#v", np.Spec.Ingress)
				}
			}
			assertNoNewPlaceholders(t, component, out)
		})
	}

	t.Run("ingress-external-nginx preserves prior Service annotations", func(t *testing.T) {
		overlayDir, err := os.MkdirTemp(".", ".tmp-ext-nginx-merge-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(overlayDir) })
		overlay := `apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../aks
patches:
  - target:
      kind: Service
      name: apexload-controller
    patch: |-
      apiVersion: v1
      kind: Service
      metadata:
        name: apexload-controller
        annotations:
          external-dns.alpha.kubernetes.io/hostname: apexload.corp.internal
components:
  - ../components/ingress-external-nginx
`
		if err := os.WriteFile(filepath.Join(overlayDir, "kustomization.yaml"), []byte(overlay), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(kubectl, "kustomize", overlayDir).CombinedOutput()
		if err != nil {
			t.Fatalf("kubectl kustomize annotation merge: %v\n%s", err, out)
		}
		svc := mustCustomerNetDoc(t, decodeCustomerNetDocs(t, out), "Service", "apexload-controller")
		if svc.Metadata.Annotations["external-dns.alpha.kubernetes.io/hostname"] != "apexload.corp.internal" ||
			svc.Metadata.Annotations["service.beta.kubernetes.io/azure-load-balancer-internal"] != "true" {
			t.Fatalf("annotations were not merged: %#v", svc.Metadata.Annotations)
		}
	})

	t.Run("ingress-external-nginx preserves aks-scaleout peer ingress rule", func(t *testing.T) {
		overlayDir, err := os.MkdirTemp(".", ".tmp-ext-nginx-scaleout-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(overlayDir) })
		overlay := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../aks-scaleout\ncomponents:\n  - ../components/ingress-external-nginx\n"
		if err := os.WriteFile(filepath.Join(overlayDir, "kustomization.yaml"), []byte(overlay), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(kubectl, "kustomize", overlayDir).CombinedOutput()
		if err != nil {
			t.Fatalf("kubectl kustomize scaleout external nginx: %v\n%s", err, out)
		}
		np := mustCustomerNetDoc(t, decodeCustomerNetDocs(t, out), "NetworkPolicy", "apexload-controller-ingress")
		if len(np.Spec.Ingress) < 2 || len(np.Spec.Ingress[0].From) != 1 || np.Spec.Ingress[0].From[0].IPBlock == nil {
			t.Fatalf("expected ipBlock rule[0] and preserved scaleout peer rule[1], got %#v", np.Spec.Ingress)
		}
	})

	t.Run("aks-scaleout slot generators inherit pull secrets, trusted CA, and proxy", func(t *testing.T) {
		overlayDir, err := os.MkdirTemp(".", ".tmp-scaleout-component-test-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(overlayDir) })
		overlay := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../aks-scaleout\ncomponents:\n  - ../components/image-pull-secrets\n  - ../components/trusted-ca\n  - ../components/proxy\n"
		if err := os.WriteFile(filepath.Join(overlayDir, "kustomization.yaml"), []byte(overlay), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(kubectl, "kustomize", overlayDir).CombinedOutput()
		if err != nil {
			t.Fatalf("kubectl kustomize aks-scaleout: %v\n%s", err, out)
		}
		docs := decodeCustomerNetDocs(t, out)
		for _, stsName := range []string{
			"apexload-generator",
			"apexload-generator-slot-1",
			"apexload-generator-slot-2",
			"apexload-generator-slot-3",
			"apexload-generator-slot-4",
			"apexload-generator-slot-5",
			"apexload-generator-slot-6",
			"apexload-generator-slot-7",
		} {
			sts := mustCustomerNetDoc(t, docs, "StatefulSet", stsName)
			if len(sts.Spec.Template.Spec.ImagePullSecrets) != 1 || sts.Spec.Template.Spec.ImagePullSecrets[0].Name != "apexload-registry-pull" {
				t.Fatalf("%s missing imagePullSecrets: %#v", stsName, sts.Spec.Template.Spec.ImagePullSecrets)
			}
			env := mustDocEnvMap(t, sts, "generator")
			if env["SSL_CERT_DIR"] != "/etc/ssl/certs:/etc/apexload/extra-ca" ||
				env["NODE_EXTRA_CA_CERTS"] != "/etc/apexload/extra-ca/ca.crt" ||
				env["APEXLOAD_HTTP_PROXY_MODE_DEFAULT"] != "none" ||
				env["HTTPS_PROXY"] == "" || env["NO_PROXY"] == "" {
				t.Fatalf("%s missing trusted-ca or proxy env: %#v", stsName, env)
			}
		}
		assertNoNewPlaceholdersAgainst(t, "aks-scaleout", scaleOutBaseOut, out)
	})

	t.Run("aks-java-vuser sidecar does not inherit proxy or extra-ca", func(t *testing.T) {
		overlayDir, err := os.MkdirTemp(".", ".tmp-javavuser-component-test-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(overlayDir) })
		overlay := "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\nresources:\n  - ../aks-java-vuser\ncomponents:\n  - ../components/trusted-ca\n  - ../components/proxy\n"
		if err := os.WriteFile(filepath.Join(overlayDir, "kustomization.yaml"), []byte(overlay), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(kubectl, "kustomize", overlayDir).CombinedOutput()
		if err != nil {
			t.Fatalf("kubectl kustomize aks-java-vuser: %v\n%s", err, out)
		}
		gen := mustCustomerNetDoc(t, decodeCustomerNetDocs(t, out), "StatefulSet", "apexload-generator")
		assertNoSidecarProxyOrCA(t, gen)
	})
}
