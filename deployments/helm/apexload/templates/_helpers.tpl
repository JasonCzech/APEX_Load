{{- define "apexload.namespace" -}}
{{- default .Release.Namespace .Values.namespace.name -}}
{{- end -}}

{{- define "apexload.labels" -}}
app.kubernetes.io/part-of: apexload
app.kubernetes.io/managed-by: Helm
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version | replace "+" "_" }}
{{- end -}}

{{- /*
Normalize restart-control values in the templates rather than relying on
values.yaml being merged. Helm upgrades performed with --reuse-values can
carry forward a legacy release that has no restartControls map (or only the
keys supplied with --set), so every missing key must inherit the current
chart default while explicit false values remain false.
*/ -}}
{{- define "apexload.restartControls" -}}
{{- $effective := dict
      "enabled" true
      "allowForce" true
      "controllerDeployment" "apexload-controller"
      "generatorStatefulSet" "apexload-generator"
      "generatorSelector" "app.kubernetes.io/name=apexload-generator" -}}
{{- $configured := .Values.restartControls | default dict -}}
{{- range $key := keys $effective -}}
{{- if hasKey $configured $key -}}
{{- $_ := set $effective $key (get $configured $key) -}}
{{- end -}}
{{- end -}}
{{- toJson $effective -}}
{{- end -}}

{{- define "apexload.controllerScaleOut" -}}
{{- $controller := .Values.controller | default dict -}}
{{- $configured := dict -}}
{{- if and (kindIs "map" $controller) (hasKey $controller "scaleOut") (kindIs "map" (index $controller "scaleOut")) -}}
{{- $configured = index $controller "scaleOut" -}}
{{- end -}}
{{- $autoscalingEnabled := false -}}
{{- if and (hasKey $configured "autoscaling") (kindIs "map" (index $configured "autoscaling")) -}}
{{- $autoscalingEnabled = not (empty (index (index $configured "autoscaling") "enabled")) -}}
{{- end -}}
{{- $defaultMaxSlots := ternary 8 2 $autoscalingEnabled -}}
{{- $effective := dict
      "enabled" false
      "maxSlots" $defaultMaxSlots
      "standbys" 1
      "peerSecretName" "apexload-controller-peer"
      "peerSecretKey" "peer.key"
      "peerScheme" ""
      "peerCASecretName" ""
      "peerCASecretKey" "ca.crt"
      "peerTLSSecretName" ""
      "peerTLSServerName" ""
      "peerListenerTLSSecretName" ""
      "peerMeshMTLS" false
      "peerPort" 8090 -}}
{{- range $key := keys $effective -}}
{{- if hasKey $configured $key -}}
{{- $val := get $configured $key -}}
{{- if or (eq $key "maxSlots") (eq $key "peerPort") -}}
{{- if not (kindIs "invalid" $val) -}}
{{- $_ := set $effective $key (int $val) -}}
{{- end -}}
{{- else -}}
{{- $_ := set $effective $key $val -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- toJson $effective -}}
{{- end -}}

{{- define "apexload.controllerAutoscaling" -}}
{{- $scaleOut := include "apexload.controllerScaleOut" . | fromJson -}}
{{- $defaultMax := add (int $scaleOut.maxSlots) (int $scaleOut.standbys) -}}
{{- $effective := dict
      "enabled" false
      "pollingInterval" 15
      "cooldownPeriod" 120
      "minReplicaCount" (max 2 (add 1 (int $scaleOut.standbys)))
      "maxReplicaCount" (max 2 $defaultMax)
      "prometheusServerAddress" (.Values.keda.prometheusServerAddress | default "") -}}
{{- $controller := .Values.controller | default dict -}}
{{- if and (kindIs "map" $controller) (hasKey $controller "scaleOut") (kindIs "map" (index $controller "scaleOut")) -}}
{{- $so := index $controller "scaleOut" -}}
{{- if and (hasKey $so "autoscaling") (kindIs "map" (index $so "autoscaling")) -}}
{{- $cfg := index $so "autoscaling" -}}
{{- range $key := keys $effective -}}
{{- if hasKey $cfg $key -}}
{{- $val := get $cfg $key -}}
{{- if or (eq $key "minReplicaCount") (eq $key "maxReplicaCount") -}}
{{- if and (not (kindIs "invalid" $val)) (gt (int $val) 0) -}}
{{- $_ := set $effective $key (int $val) -}}
{{- end -}}
{{- else if or (ne $key "prometheusServerAddress") (ne (trim (toString $val)) "") -}}
{{- $_ := set $effective $key $val -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if not $scaleOut.enabled -}}
{{- $_ := set $effective "enabled" false -}}
{{- end -}}
{{- toJson $effective -}}
{{- end -}}

{{- define "apexload.requiredCleanValue" -}}
{{- $name := index . 0 -}}
{{- $value := toString (index . 1) -}}
{{- if or (eq (trim $value) "") (regexMatch "(?i)(changeme|change-me|example\\.com|CHANGE-ME|\\$\\{[A-Z0-9_]+\\})" $value) -}}
{{- fail (printf "%s must be set to a non-placeholder value" $name) -}}
{{- end -}}
{{- $value -}}
{{- end -}}

{{- define "apexload.controllerImage" -}}
{{- $registry := include "apexload.requiredCleanValue" (list "image.registry" .Values.image.registry) -}}
{{- printf "%s/%s:%s" $registry .Values.image.controllerRepository .Values.image.tag -}}
{{- end -}}

{{- define "apexload.generatorImage" -}}
{{- $registry := include "apexload.requiredCleanValue" (list "image.registry" .Values.image.registry) -}}
{{- printf "%s/%s:%s" $registry .Values.image.generatorRepository .Values.image.tag -}}
{{- end -}}



{{- define "apexload.javaVuserRunnerImage" -}}
{{- $registry := include "apexload.requiredCleanValue" (list "image.registry" .Values.image.registry) -}}
{{- /* The runner has only a standard release coordinate. Strip any global
      controller/generator profile and derive the published standard tag. */ -}}
{{- $releaseTag := regexReplaceAll "(-standard|-enterprise)$" .Values.image.tag "" -}}
{{- $defaultTag := printf "%s-standard" $releaseTag -}}
{{- $tag := default $defaultTag .Values.javaVuser.runner.image.tag -}}
{{- printf "%s/%s:%s" $registry .Values.javaVuser.runner.image.repository $tag -}}
{{- end -}}

{{- define "apexload.wrappingKeyVaultKeyId" -}}
{{- coalesce .Values.projectSecrets.wrappingKeyVaultKeyId .Values.bruno.keyVaultKeyId -}}
{{- end -}}

{{- define "apexload.wrappingMasterKey" -}}
{{- coalesce .Values.projectSecrets.wrappingMasterKey .Values.bruno.artifactMasterKey -}}
{{- end -}}

{{- define "apexload.importAssetsClaimName" -}}
{{- default "apexload-controller-import-assets" .Values.importAssets.persistence.existingClaim -}}
{{- end -}}

{{/* One fleet identity shared by the controller and every KEDA query. */}}
{{- define "apexload.fleetID" -}}
{{- $id := default (printf "%s/%s" (include "apexload.namespace" .) .Release.Name) .Values.keda.fleetID -}}
{{- if or (not (regexMatch "^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$" $id)) (contains "change-me" (lower $id)) -}}
{{- fail "keda.fleetID must be 1-128 letters, digits, underscores, dots, colons, slashes, or hyphens" -}}
{{- end -}}
{{- $id -}}
{{- end -}}

{{- define "apexload.archiveStagingClaimName" -}}
{{- $values := include "apexload.upgradeValues" . | fromJson -}}
{{- default "apexload-controller-archive-staging" $values.archiveStaging.persistence.existingClaim -}}
{{- end -}}

{{/* Defaults for sections introduced after the first enterprise chart. Reused
release values bypass values.yaml; deep overwrite preserves explicit false,
empty lists and operator overrides while filling missing nested keys. */}}
{{- define "apexload.upgradeValues" -}}
{{- $defaults := .Files.Get "defaults/upgrade.yaml" | fromYaml -}}
{{- $configured := pick .Values "http3" "archiveStaging" "networkPolicy" "trustedCA" "proxy" -}}
{{- mustMergeOverwrite $defaults $configured | toJson -}}
{{- end -}}

{{- define "apexload.imagePullSecrets" -}}
{{- $raw := list -}}
{{- if and (kindIs "map" .Values.image) (hasKey .Values.image "pullSecrets") -}}
{{- $raw = index .Values.image "pullSecrets" | default list -}}
{{- end -}}
{{- $seen := dict -}}
{{- $out := list -}}
{{- range $entry := $raw -}}
{{- $name := "" -}}
{{- if kindIs "string" $entry -}}
{{- $name = trim $entry -}}
{{- else if and (kindIs "map" $entry) (eq (len $entry) 1) (hasKey $entry "name") (kindIs "string" (index $entry "name")) -}}
{{- $name = trim (index $entry "name") -}}
{{- else -}}
{{- fail "image.pullSecrets entries must be secret name strings or {name: <secret>} objects" -}}
{{- end -}}
{{- if or (eq $name "") (gt (len $name) 253) (not (regexMatch "^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)*$" $name)) -}}
{{- fail (printf "image.pullSecrets contains invalid Secret name %q" $name) -}}
{{- end -}}
{{- if not (hasKey $seen $name) -}}
{{- $_ := set $seen $name true -}}
{{- $out = append $out (dict "name" $name) -}}
{{- end -}}
{{- end -}}
{{- if $out -}}
imagePullSecrets:
{{ toYaml $out }}
{{- end -}}
{{- end -}}

{{- define "apexload.trustedCA" -}}
{{- $values := include "apexload.upgradeValues" . | fromJson -}}
{{- $cfg := $values.trustedCA | default dict -}}
{{- $configMap := trim (toString (default "" $cfg.configMap)) -}}
{{- $key := trim (toString (default "ca.crt" $cfg.key)) -}}
{{- if ne $configMap "" -}}
{{- if or (gt (len $configMap) 253) (not (regexMatch "^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)*$" $configMap)) -}}
{{- fail (printf "trustedCA.configMap must be a valid DNS subdomain name, got %q" $configMap) -}}
{{- end -}}
{{- if or (eq $key "") (gt (len $key) 253) (not (regexMatch "^[A-Za-z0-9._-]+$" $key)) (regexMatch "^(\\.$|\\.\\.)" $key) -}}
{{- fail (printf "trustedCA.key must be a safe ConfigMap key name, got %q" $key) -}}
{{- end -}}
{{- end -}}
{{- $revision := trim (toString (default "" $cfg.revision)) -}}
{{- if or (gt (len $revision) 63) (not (regexMatch "^[A-Za-z0-9._-]*$" $revision)) -}}
{{- fail (printf "trustedCA.revision must be at most 63 letters, digits, dots, underscores, or hyphens, got %q" $revision) -}}
{{- end -}}
{{- if and (ne $revision "") (eq $configMap "") -}}
{{- fail "trustedCA.revision requires trustedCA.configMap" -}}
{{- end -}}
{{- toJson (dict "configMap" $configMap "key" $key "revision" $revision) -}}
{{- end -}}

{{- define "apexload.trustedCAEnv" -}}
{{- $ca := include "apexload.trustedCA" . | fromJson -}}
{{- if ne $ca.configMap "" -}}
- name: SSL_CERT_DIR
  value: "/etc/ssl/certs:/etc/apexload/extra-ca"
- name: NODE_EXTRA_CA_CERTS
  value: {{ printf "/etc/apexload/extra-ca/%s" $ca.key | quote }}
{{- end -}}
{{- end -}}

{{- define "apexload.trustedCAMount" -}}
{{- $ca := include "apexload.trustedCA" . | fromJson -}}
{{- if ne $ca.configMap "" -}}
- name: extra-ca
  mountPath: /etc/apexload/extra-ca
  readOnly: true
{{- end -}}
{{- end -}}

{{- define "apexload.trustedCAVolume" -}}
{{- $ca := include "apexload.trustedCA" . | fromJson -}}
{{- if ne $ca.configMap "" -}}
- name: extra-ca
  configMap:
    name: {{ $ca.configMap | quote }}
    defaultMode: 0444
    items:
      - key: {{ $ca.key | quote }}
        path: {{ $ca.key | quote }}
{{- end -}}
{{- end -}}

{{- define "apexload.proxyConfig" -}}
{{- $values := include "apexload.upgradeValues" . | fromJson -}}
{{- $cfg := $values.proxy | default dict -}}
{{- $httpProxy := trim (toString (default "" $cfg.httpProxy)) -}}
{{- $httpsProxy := trim (toString (default "" $cfg.httpsProxy)) -}}
{{- $noProxy := trim (toString (default "" $cfg.noProxy)) -}}
{{- $engineMode := trim (toString (default "" $cfg.httpEngineDefaultMode)) -}}
{{- $integrationProxy := trim (toString (default "" $cfg.integrationProxy)) -}}
{{- $controllerEnabled := true -}}
{{- if hasKey $cfg "controllerEnabled" -}}
{{- $val := index $cfg "controllerEnabled" -}}
{{- if not (kindIs "invalid" $val) -}}
{{- if not (kindIs "bool" $val) -}}
{{- fail (printf "proxy.controllerEnabled must be a boolean, got %T" $val) -}}
{{- end -}}
{{- $controllerEnabled = $val -}}
{{- end -}}
{{- end -}}
{{- $generatorEnabled := true -}}
{{- if hasKey $cfg "generatorEnabled" -}}
{{- $val := index $cfg "generatorEnabled" -}}
{{- if not (kindIs "invalid" $val) -}}
{{- if not (kindIs "bool" $val) -}}
{{- fail (printf "proxy.generatorEnabled must be a boolean, got %T" $val) -}}
{{- end -}}
{{- $generatorEnabled = $val -}}
{{- end -}}
{{- end -}}
{{- $proxyURLPattern := "^https?://(?:[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?(?:\\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*|\\[(?:(?:[0-9A-Fa-f]{1,4}:){7}[0-9A-Fa-f]{1,4}|(?:[0-9A-Fa-f]{1,4}:){1,7}:|(?:[0-9A-Fa-f]{1,4}:){1,6}:[0-9A-Fa-f]{1,4}|(?:[0-9A-Fa-f]{1,4}:){1,5}(?::[0-9A-Fa-f]{1,4}){1,2}|(?:[0-9A-Fa-f]{1,4}:){1,4}(?::[0-9A-Fa-f]{1,4}){1,3}|(?:[0-9A-Fa-f]{1,4}:){1,3}(?::[0-9A-Fa-f]{1,4}){1,4}|(?:[0-9A-Fa-f]{1,4}:){1,2}(?::[0-9A-Fa-f]{1,4}){1,5}|[0-9A-Fa-f]{1,4}:(?:(?::[0-9A-Fa-f]{1,4}){1,6})|:(?:(?::[0-9A-Fa-f]{1,4}){1,7}|:))\\])(?::(?:6553[0-5]|655[0-2][0-9]|65[0-4][0-9]{2}|6[0-4][0-9]{3}|[1-5][0-9]{4}|[1-9][0-9]{0,3}))?(?:/[^?#\\\\\\s\\x00-\\x1F\\x7F]*)?$" -}}
{{- if and (ne $httpProxy "") (not (regexMatch $proxyURLPattern $httpProxy)) -}}
{{- fail "proxy.httpProxy must be a valid http:// or https:// URL without credentials, query, fragment, whitespace, backslash, or control characters" -}}
{{- end -}}
{{- if and (ne $httpsProxy "") (not (regexMatch $proxyURLPattern $httpsProxy)) -}}
{{- fail "proxy.httpsProxy must be a valid http:// or https:// URL without credentials, query, fragment, whitespace, backslash, or control characters" -}}
{{- end -}}
{{- if regexMatch "[\\x00-\\x1F\\x7F]" $noProxy -}}
{{- fail "proxy.noProxy must not contain control characters" -}}
{{- end -}}
{{- if and (or (ne $httpProxy "") (ne $httpsProxy "")) (or $controllerEnabled $generatorEnabled) (eq $noProxy "") -}}
{{- fail "proxy.noProxy must be set when proxy.httpProxy or proxy.httpsProxy is set: without it, in-cluster and private-endpoint calls (the Kubernetes API, the pod and service CIDRs, .svc names, PostgreSQL, Redis, Blob, Key Vault) are sent to the proxy. Start from the noProxy list in examples/aks-egress-locked.yaml" -}}
{{- end -}}
{{- if not (has $engineMode (list "" "none" "system")) -}}
{{- fail (printf "proxy.httpEngineDefaultMode must be empty, none, or system, got %q" $engineMode) -}}
{{- end -}}
{{- if not (has $integrationProxy (list "" "off" "env" "env-strict")) -}}
{{- fail (printf "proxy.integrationProxy must be empty, off, env, or env-strict, got %q" $integrationProxy) -}}
{{- end -}}
{{- toJson (dict "httpProxy" $httpProxy "httpsProxy" $httpsProxy "noProxy" $noProxy "httpEngineDefaultMode" $engineMode "integrationProxy" $integrationProxy "controllerEnabled" $controllerEnabled "generatorEnabled" $generatorEnabled) -}}
{{- end -}}

{{- define "apexload.proxyEnv" -}}
{{- $root := index . 0 -}}
{{- $role := index . 1 -}}
{{- $cfg := include "apexload.proxyConfig" $root | fromJson -}}
{{- $enabled := ternary $cfg.controllerEnabled $cfg.generatorEnabled (eq $role "controller") -}}
{{- $env := list -}}
{{- if $enabled -}}
{{- if ne $cfg.httpProxy "" -}}
{{- $env = append $env (dict "name" "HTTP_PROXY" "value" $cfg.httpProxy) -}}
{{- $env = append $env (dict "name" "http_proxy" "value" $cfg.httpProxy) -}}
{{- end -}}
{{- if ne $cfg.httpsProxy "" -}}
{{- $env = append $env (dict "name" "HTTPS_PROXY" "value" $cfg.httpsProxy) -}}
{{- $env = append $env (dict "name" "https_proxy" "value" $cfg.httpsProxy) -}}
{{- end -}}
{{- if ne $cfg.noProxy "" -}}
{{- $env = append $env (dict "name" "NO_PROXY" "value" $cfg.noProxy) -}}
{{- $env = append $env (dict "name" "no_proxy" "value" $cfg.noProxy) -}}
{{- end -}}
{{- end -}}
{{- if and (eq $role "controller") (ne $cfg.integrationProxy "") -}}
{{- $env = append $env (dict "name" "APEXLOAD_INTEGRATION_PROXY" "value" $cfg.integrationProxy) -}}
{{- end -}}
{{- if ne $cfg.httpEngineDefaultMode "" -}}
{{- $env = append $env (dict "name" "APEXLOAD_HTTP_PROXY_MODE_DEFAULT" "value" $cfg.httpEngineDefaultMode) -}}
{{- end -}}
{{- if $env -}}
{{ toYaml $env }}
{{- end -}}
{{- end -}}

{{- define "apexload.controllerService" -}}
{{- $controller := .Values.controller | default dict -}}
{{- $configured := dict -}}
{{- if and (kindIs "map" $controller) (hasKey $controller "service") (kindIs "map" (index $controller "service")) -}}
{{- $configured = index $controller "service" -}}
{{- end -}}
{{- $type := trim (toString (default "ClusterIP" $configured.type)) -}}
{{- $annotations := dict -}}
{{- if and (hasKey $configured "annotations") (kindIs "map" (index $configured "annotations")) -}}
{{- $annotations = index $configured "annotations" -}}
{{- end -}}
{{- $internalAnnotation := "service.beta.kubernetes.io/azure-load-balancer-internal" -}}
{{- $internalSet := false -}}
{{- $internal := false -}}
{{- if and (hasKey $configured "internal") (not (kindIs "invalid" (index $configured "internal"))) -}}
{{- if not (kindIs "bool" (index $configured "internal")) -}}
{{- fail (printf "controller.service.internal must be true or false, got %v" (index $configured "internal")) -}}
{{- end -}}
{{- $internalSet = true -}}
{{- $internal = index $configured "internal" -}}
{{- end -}}
{{- $haLeaderRoutingHandled := false -}}
{{- if and (hasKey $configured "haLeaderRoutingHandled") (kindIs "bool" (index $configured "haLeaderRoutingHandled")) -}}
{{- $haLeaderRoutingHandled = index $configured "haLeaderRoutingHandled" -}}
{{- end -}}
{{- $trafficPolicy := trim (toString (default "" $configured.externalTrafficPolicy)) -}}
{{- $lbIP := trim (toString (default "" $configured.loadBalancerIP)) -}}
{{- $lbRanges := list -}}
{{- if and (hasKey $configured "loadBalancerSourceRanges") (index $configured "loadBalancerSourceRanges") -}}
{{- $lbRanges = index $configured "loadBalancerSourceRanges" -}}
{{- end -}}
{{- if not (has $type (list "ClusterIP" "NodePort" "LoadBalancer")) -}}
{{- fail (printf "controller.service.type must be ClusterIP, NodePort, or LoadBalancer, got %q" $type) -}}
{{- end -}}
{{- if and (eq $type "ClusterIP") (ne $trafficPolicy "") -}}
{{- fail "controller.service.externalTrafficPolicy is only valid when controller.service.type is NodePort or LoadBalancer" -}}
{{- end -}}
{{- if not (has $trafficPolicy (list "" "Cluster" "Local")) -}}
{{- fail (printf "controller.service.externalTrafficPolicy must be Cluster or Local, got %q" $trafficPolicy) -}}
{{- end -}}
{{- if and (ne $type "LoadBalancer") (or (ne $lbIP "") (gt (len $lbRanges) 0)) -}}
{{- fail "controller.service.loadBalancerIP and loadBalancerSourceRanges are only valid when controller.service.type is LoadBalancer" -}}
{{- end -}}
{{- if and $internalSet (ne $type "LoadBalancer") -}}
{{- fail "controller.service.internal is only valid when controller.service.type is LoadBalancer" -}}
{{- end -}}
{{- if eq $type "LoadBalancer" -}}
{{- $annotated := hasKey $annotations $internalAnnotation -}}
{{- if and $annotated (not (has (toString (index $annotations $internalAnnotation)) (list "true" "false"))) -}}
{{- fail (printf "the %s annotation must be exactly \"true\" or \"false\" (Azure treats any other value, including \"True\", as a public load balancer), got %q" $internalAnnotation (toString (index $annotations $internalAnnotation))) -}}
{{- end -}}
{{- if and (not $internalSet) (not $annotated) -}}
{{- fail (printf "controller.service.type=LoadBalancer requires controller.service.internal: true (private frontend on the cluster VNet) or false (PUBLIC frontend serving plain HTTP on the controller port). Azure creates a public load balancer when the %s annotation is absent, so the chart does not guess" $internalAnnotation) -}}
{{- end -}}
{{- if and $internalSet $annotated (ne (toString (index $annotations $internalAnnotation)) (toString $internal)) -}}
{{- fail (printf "controller.service.internal=%v contradicts the %s annotation in controller.service.annotations" $internal $internalAnnotation) -}}
{{- end -}}
{{- if and $internalSet $internal -}}
{{- $annotations = merge (dict $internalAnnotation "true") $annotations -}}
{{- end -}}
{{- end -}}
{{- toJson (dict "type" $type "annotations" $annotations "externalTrafficPolicy" $trafficPolicy "loadBalancerIP" $lbIP "loadBalancerSourceRanges" $lbRanges "haLeaderRoutingHandled" $haLeaderRoutingHandled) -}}
{{- end -}}

{{/*
HTTP/3 settings shared by the controller and every generator: the flag, the
operator QUIC limits that are set, and the UDP counter scope. Chart pods do
not use hostNetwork, so each has its own network namespace and its UDP
drop counters are attributable to it.
*/}}
{{- define "apexload.http3Env" -}}
{{- $values := include "apexload.upgradeValues" . | fromJson -}}
- name: APEXLOAD_HTTP3
  value: {{ $values.http3.enabled | quote }}
- name: APEXLOAD_UDP_COUNTER_SCOPE
  value: pod
{{- range $key, $env := dict "initialStreamReceiveWindow" "APEXLOAD_QUIC_INITIAL_STREAM_RECEIVE_WINDOW" "maxStreamReceiveWindow" "APEXLOAD_QUIC_MAX_STREAM_RECEIVE_WINDOW" "initialConnectionReceiveWindow" "APEXLOAD_QUIC_INITIAL_CONNECTION_RECEIVE_WINDOW" "maxConnectionReceiveWindow" "APEXLOAD_QUIC_MAX_CONNECTION_RECEIVE_WINDOW" "maxResponseHeaderBytes" "APEXLOAD_QUIC_MAX_RESPONSE_HEADER_BYTES" "initialPacketSize" "APEXLOAD_QUIC_INITIAL_PACKET_SIZE" }}
{{- $value := int64 (index $values.http3.quic $key) }}
{{- if gt $value 0 }}
- name: {{ $env }}
  value: {{ $value | toString | quote }}
{{- end }}
{{- end }}
{{- if $values.http3.quic.disablePathMTUDiscovery }}
- name: APEXLOAD_QUIC_DISABLE_PATH_MTU_DISCOVERY
  value: "true"
{{- end }}
{{- end -}}

{{/* Egress rules every profile shares: DNS, then the load-test targets. */}}
{{- define "apexload.egressTargetRules" -}}
{{- $values := include "apexload.upgradeValues" . | fromJson -}}
{{- $egress := $values.networkPolicy.egress -}}
- to:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: {{ $egress.dns.namespace }}
      podSelector:
        matchLabels:
{{ toYaml $egress.dns.podLabels | indent 10 }}
  ports:
    - protocol: UDP
      port: 53
    - protocol: TCP
      port: 53
{{- if and $egress.targets.cidrs (or $egress.targets.tcpPorts $egress.targets.udpPorts) }}
- to:
{{- range $egress.targets.cidrs }}
    - ipBlock:
        cidr: {{ . }}
{{- $cidr := . }}
{{- $except := list }}
{{- range $egress.targets.exceptCidrs }}
{{- if eq (contains ":" .) (contains ":" $cidr) }}
{{- $except = append $except . }}
{{- end }}
{{- end }}
{{- if $except }}
        except:
{{ toYaml $except | indent 10 }}
{{- end }}
{{- end }}
  ports:
{{- range $egress.targets.tcpPorts }}
    - protocol: TCP
      port: {{ . }}
{{- end }}
{{- range $egress.targets.udpPorts }}
    - protocol: UDP
      port: {{ . }}
{{- end }}
{{- end }}
{{- end -}}
