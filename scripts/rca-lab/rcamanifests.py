"""The root-cause lab's Kubernetes objects, as plain data. Nothing here acts on anything."""
from __future__ import annotations

import json

NAMESPACE = "rca-lab"
ROLES = ("gateway", "service", "consumer", "exporter")
# The agent is the measuring side, so it is not in the namespace that is measured.
AGENT, AGENT_NAMESPACE = "collector-agent", NAMESPACE + "-agent"
THIRD_PARTY = ("postgres", "kafka", "prometheus", "otel-collector")
GATEWAY_NODE_PORT, PROMETHEUS_NODE_PORT = 30080, 30090
# Prometheus as the collector agent sees it: a controller refuses loopback addresses, so
# it cannot ask the port on the host. The range is the one kind gives its Services.
PROMETHEUS_ORIGIN, SERVICE_RANGE = f"http://prometheus.{NAMESPACE}.svc.cluster.local:9090", "10.96.0.0/16"
# How long a new service pod takes to answer at all, and then to answer as fast
# as usual (the restart fault).
STARTUP_DELAY, WARMUP = "8s", "60s"


def kind_config(ports: dict) -> dict:
    """One node, with the gateway and Prometheus on this host's loopback address only."""
    return {"kind": "Cluster", "apiVersion": "kind.x-k8s.io/v1alpha4", "nodes": [{
        "role": "control-plane",
        "extraPortMappings": [
            {"containerPort": node_port, "hostPort": ports[name], "listenAddress": "127.0.0.1", "protocol": "TCP"}
            for name, node_port in (("gateway", GATEWAY_NODE_PORT), ("prometheus", PROMETHEUS_NODE_PORT))],
    }]}


def _object(kind: str, name: str, api: str = "v1", namespaced: bool = True, **body) -> dict:
    metadata = {"name": name, "labels": {"app": name}}
    if namespaced:
        metadata["namespace"] = NAMESPACE
    return {"apiVersion": api, "kind": kind, "metadata": metadata, **body}


def _service(name: str, port: int, node_port: int | None = None, target: int | None = None, headless: bool = False) -> dict:
    entry = {"port": port, "targetPort": target or port}
    spec = {"selector": {"app": name}, "ports": [entry]}
    if node_port:
        spec["type"], entry["nodePort"] = "NodePort", node_port
    if headless:
        spec.update(clusterIP="None", publishNotReadyAddresses=True)
    return _object("Service", name, spec=spec)


def _workload(name: str, image: str, cpu: str, memory: str, *, env: list | None = None, args: list | None = None,
              ports: list | None = None, probe: dict | None = None, volumes: list | None = None, mounts: list | None = None,
              account: str | None = None, user: int, kind: str = "Deployment") -> dict:
    container = {
        "name": name, "image": image, "imagePullPolicy": "Never",
        "resources": {"requests": {"cpu": "50m", "memory": memory}, "limits": {"cpu": cpu, "memory": memory}},
        "securityContext": {"allowPrivilegeEscalation": False, "capabilities": {"drop": ["ALL"]}},
        "env": env or [], "ports": ports or [], "volumeMounts": mounts or [],
    }
    if args:
        container["args"] = args
    if probe:
        container["readinessProbe"] = {**probe, "periodSeconds": 2, "timeoutSeconds": 2, "failureThreshold": 2}
    pod = {
        "automountServiceAccountToken": account is not None,
        # The broker's image reads every KAFKA_* variable as configuration, and
        # Kubernetes would add some for the Service of that name.
        "enableServiceLinks": False,
        "terminationGracePeriodSeconds": 5,
        "securityContext": {"runAsNonRoot": True, "runAsUser": user, "runAsGroup": user, "fsGroup": user,
                            "seccompProfile": {"type": "RuntimeDefault"}},
        "containers": [container], "volumes": volumes or [],
    }
    if account:
        pod["serviceAccountName"] = account
    spec = {"replicas": 1, "selector": {"matchLabels": {"app": name}},
            "template": {"metadata": {"labels": {"app": name}}, "spec": pod}}
    if kind == "StatefulSet":
        spec["serviceName"] = name
    else:
        spec["strategy"] = {"type": "Recreate"}
    return _object(kind, name, "apps/v1", spec=spec)


def _values(**values: str) -> list:
    return [{"name": name, "value": value} for name, value in values.items()]


def prometheus_config() -> dict:
    relabel = lambda source, target: {"source_labels": [source], "target_label": target}  # noqa: E731
    return {
        "global": {"scrape_interval": "5s", "scrape_timeout": "4s"},
        "scrape_configs": [
            {"job_name": "pods", "honor_labels": True,
             "kubernetes_sd_configs": [{"role": "pod", "namespaces": {"names": [NAMESPACE]}}],
             "relabel_configs": [
                 {"source_labels": ["__meta_kubernetes_pod_container_port_name"], "regex": "metrics", "action": "keep"},
                 relabel("__meta_kubernetes_namespace", "namespace"), relabel("__meta_kubernetes_pod_name", "pod"),
                 relabel("__meta_kubernetes_pod_label_app", "job"), relabel("__meta_kubernetes_pod_label_app", "service")]},
            {"job_name": "cadvisor", "scheme": "https", "metrics_path": "/metrics/cadvisor", "honor_labels": True,
             "kubernetes_sd_configs": [{"role": "node"}],
             "authorization": {"credentials_file": "/var/run/secrets/kubernetes.io/serviceaccount/token"},
             # The lab's own kubelet has a certificate it signed itself.
             "tls_config": {"insecure_skip_verify": True},
             "metric_relabel_configs": [{"source_labels": ["namespace"], "regex": NAMESPACE, "action": "keep"}]},
        ],
    }


def collector_config() -> dict:
    """Spans in; requests, errors and durations of each service out, for Prometheus."""
    return {
        "receivers": {"otlp": {"protocols": {"http": {"endpoint": "0.0.0.0:4318"}}}},
        "connectors": {"spanmetrics": {}},
        "exporters": {"prometheus": {"endpoint": "0.0.0.0:8889"}},
        "service": {"pipelines": {
            "traces": {"receivers": ["otlp"], "exporters": ["spanmetrics"]},
            "metrics": {"receivers": ["spanmetrics"], "exporters": ["prometheus"]}}},
    }


def objects(images: dict, password: str) -> list[dict]:
    """Every object of the lab. images maps "sut" and each third party to a tag the node already holds."""
    sut = images["sut"]
    secret_url = {"name": "DATABASE_URL", "valueFrom": {"secretKeyRef": {"name": "database", "key": "url"}}}
    tracing = _values(OTEL_EXPORTER_OTLP_ENDPOINT="http://otel-collector:4318")
    metrics = [{"name": "metrics", "containerPort": 8080}]
    healthy = {"httpGet": {"path": "/healthz", "port": 8080}}
    config = lambda name: [{"name": "config", "configMap": {"name": name}}]  # noqa: E731
    data = {"name": "data", "emptyDir": {}}

    def role(name: str, cpu: str, memory: str, env: list, account: str | None = None) -> dict:
        return _workload(name, sut, cpu, memory, args=[name], env=env + tracing, ports=metrics, probe=healthy, account=account, user=65532)

    def account(name: str, scope: str, rules: list) -> list[dict]:
        """A service account with rights in the lab's namespace (Role) or its cluster (ClusterRole)."""
        local = scope == "Role"
        return [
            _object(scope, name, "rbac.authorization.k8s.io/v1", namespaced=local, rules=rules),
            _object(scope + "Binding", name, "rbac.authorization.k8s.io/v1", namespaced=local,
                    roleRef={"apiGroup": "rbac.authorization.k8s.io", "kind": scope, "name": name},
                    subjects=[{"kind": "ServiceAccount", "name": name, "namespace": NAMESPACE}])]

    return [
        _object("Namespace", NAMESPACE, namespaced=False),
        _object("Secret", "database", type="Opaque", stringData={
            "password": password, "url": f"postgres://apexrca:{password}@postgres:5432/apexrca?sslmode=disable"}),
        _object("ServiceAccount", "exporter"), _object("ServiceAccount", "prometheus"),
        *account("exporter", "Role", [
            {"apiGroups": [""], "resources": ["pods"], "verbs": ["list"]},
            {"apiGroups": ["apps"], "resources": ["deployments"], "verbs": ["list"]}]),
        *account("prometheus", "Role", [{"apiGroups": [""], "resources": ["pods"], "verbs": ["get", "list", "watch"]}]),
        *account("prometheus", "ClusterRole", [
            {"apiGroups": [""], "resources": ["nodes"], "verbs": ["get", "list", "watch"]},
            {"apiGroups": [""], "resources": ["nodes/metrics"], "verbs": ["get"]}]),

        _service("postgres", 5432),
        _workload("postgres", images["postgres"], "1", "512Mi", kind="StatefulSet", user=70,
                  env=[{"name": "POSTGRES_PASSWORD", "valueFrom": {"secretKeyRef": {"name": "database", "key": "password"}}}]
                  + _values(POSTGRES_USER="apexrca", POSTGRES_DB="apexrca", PGDATA="/data/pgdata"),
                  ports=[{"containerPort": 5432}], volumes=[data], mounts=[{"name": "data", "mountPath": "/data"}],
                  probe={"exec": {"command": ["pg_isready", "-h", "127.0.0.1", "-U", "apexrca"]}}),
        _service("kafka", 9092, headless=True),
        _workload("kafka", images["kafka"], "1", "1536Mi", kind="StatefulSet", user=1000, env=_values(
            KAFKA_NODE_ID="1", KAFKA_PROCESS_ROLES="broker,controller", KAFKA_CONTROLLER_QUORUM_VOTERS="1@localhost:9093",
            KAFKA_LISTENERS="PLAINTEXT://0.0.0.0:9092,CONTROLLER://localhost:9093",
            KAFKA_ADVERTISED_LISTENERS="PLAINTEXT://kafka:9092", KAFKA_CONTROLLER_LISTENER_NAMES="CONTROLLER",
            KAFKA_LISTENER_SECURITY_PROTOCOL_MAP="PLAINTEXT:PLAINTEXT,CONTROLLER:PLAINTEXT",
            KAFKA_INTER_BROKER_LISTENER_NAME="PLAINTEXT", KAFKA_AUTO_CREATE_TOPICS_ENABLE="false",
            KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR="1", KAFKA_OFFSETS_TOPIC_NUM_PARTITIONS="1",
            KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR="1", KAFKA_TRANSACTION_STATE_LOG_MIN_ISR="1",
            KAFKA_GROUP_INITIAL_REBALANCE_DELAY_MS="0", KAFKA_LOG_DIRS="/data/kafka", KAFKA_LOG_RETENTION_BYTES="268435456",
            KAFKA_HEAP_OPTS="-Xms512m -Xmx512m"),
                  ports=[{"containerPort": 9092}], volumes=[data], mounts=[{"name": "data", "mountPath": "/data"}],
                  probe={"tcpSocket": {"port": 9092}}),

        _object("ConfigMap", "otel-collector", data={"config.yaml": json.dumps(collector_config())}),
        _service("otel-collector", 4318),
        _workload("otel-collector", images["otel-collector"], "250m", "256Mi", args=["--config=/etc/otel/config.yaml"], user=10001,
                  ports=[{"containerPort": 4318}, {"name": "metrics", "containerPort": 8889}],
                  volumes=config("otel-collector"), mounts=[{"name": "config", "mountPath": "/etc/otel"}],
                  probe={"tcpSocket": {"port": 4318}}),
        _object("ConfigMap", "prometheus", data={"prometheus.yml": json.dumps(prometheus_config())}),
        _service("prometheus", 9090, PROMETHEUS_NODE_PORT),
        _workload("prometheus", images["prometheus"], "500m", "1Gi", user=65534, account="prometheus",
                  args=["--config.file=/etc/prometheus/prometheus.yml", "--storage.tsdb.path=/data", "--storage.tsdb.retention.time=2d"],
                  ports=[{"containerPort": 9090}], volumes=[*config("prometheus"), data],
                  mounts=[{"name": "config", "mountPath": "/etc/prometheus"}, {"name": "data", "mountPath": "/data"}],
                  probe={"httpGet": {"path": "/-/ready", "port": 9090}}),

        _service("service", 8080),
        role("service", "500m", "320Mi", [secret_url, *_values(APEXRCA_STARTUP_DELAY=STARTUP_DELAY, APEXRCA_WARMUP=WARMUP)]),
        _service("gateway", 80, GATEWAY_NODE_PORT, target=8080),
        role("gateway", "500m", "128Mi", _values(APEXRCA_SERVICE_URL="http://service:8080")),
        role("consumer", "250m", "128Mi", []),
        role("exporter", "250m", "128Mi", [secret_url], account="exporter"),
    ]


def agent_objects(image: str, controller: str, collector_id: str, public_key: str, token: str) -> list[dict]:
    """The product's collector agent beside Prometheus, which is the only destination it approves."""
    target = {"pack": "prometheus-query", "destination": PROMETHEUS_ORIGIN, "prometheus": {
        "endpoint": PROMETHEUS_ORIGIN, "allow_private_http": True, "approved_cidrs": [SERVICE_RANGE]}}
    env = _values(APEXLOAD_CONTROLLER_URL=controller, APEXLOAD_COLLECTOR_ID=collector_id, APEXLOAD_MONITOR_PUBLIC_KEY=public_key,
                  APEXLOAD_COLLECTOR_PACKS="prometheus-query", APEXLOAD_COLLECTOR_ADAPTER_TARGETS="/etc/agent/targets.json",
                  APEXLOAD_COLLECTOR_SPOOL_DIRECTORY="/state/spool",
                  # The way from the node to the controller is within this host.
                  APEXLOAD_COLLECTOR_ALLOW_INSECURE="true")
    env.append({"name": "APEXLOAD_COLLECTOR_TOKEN", "valueFrom": {"secretKeyRef": {"name": AGENT, "key": "token"}}})
    objects = [
        _object("Secret", AGENT, type="Opaque", stringData={"token": token}),
        _object("ConfigMap", AGENT, data={"targets.json": json.dumps([target])}),
        _workload(AGENT, image, "250m", "128Mi", env=env, user=65532,
                  volumes=[{"name": "config", "configMap": {"name": AGENT}}, {"name": "state", "emptyDir": {}}],
                  mounts=[{"name": "config", "mountPath": "/etc/agent"}, {"name": "state", "mountPath": "/state"}]),
    ]
    for item in objects:
        item["metadata"]["namespace"] = AGENT_NAMESPACE
    return [_object("Namespace", AGENT_NAMESPACE, namespaced=False), *objects]
