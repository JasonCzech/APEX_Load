package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

// sourceTimeout bounds what one source may take of a scrape.
const sourceTimeout = 1500 * time.Millisecond

// metric is one value read from a source, under the name the usual exporter of
// it gives, where there is one.
type metric struct {
	name   string
	labels map[string]string
	value  float64
}

// exporter reads PostgreSQL, Kafka and Kubernetes when it is scraped. It also
// runs the transactions of the lock fault, so that they are not the service's.
type exporter struct {
	sources map[string]func(context.Context) ([]metric, error)
}

func startExporter(ctx context.Context, a *app, _ *http.ServeMux, _ context.CancelCauseFunc) (func(), error) {
	db, err := openDatabase("apexrca-exporter", 2)
	if err != nil {
		return nil, err
	}
	locker, err := openDatabase("apexrca-lock", 1)
	if err != nil {
		return nil, err
	}
	client, err := openKafka()
	if err != nil {
		return nil, err
	}
	e := &exporter{sources: map[string]func(context.Context) ([]metric, error){
		"postgresql": func(ctx context.Context) ([]metric, error) { return databaseMetrics(ctx, db) },
		"kafka":      func(ctx context.Context) ([]metric, error) { return lagMetrics(ctx, client) },
	}}
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		get, err := kubernetesReader("/var/run/secrets/kubernetes.io/serviceaccount")
		if err != nil {
			return nil, err
		}
		e.sources["kubernetes"] = func(ctx context.Context) ([]metric, error) { return workloadMetrics(ctx, get) }
	}
	a.metrics.MustRegister(e)
	go lockRows(ctx, a.faults, locker)
	return func() {
		client.Close()
		db.Close()
		locker.Close()
	}, nil
}

// lockRows holds every stock row in one transaction after another while the
// lock fault is set.
func lockRows(ctx context.Context, f *faults, db *sql.DB) {
	for sleep(ctx, 50*time.Millisecond) {
		hold := milliseconds(f.get(lockHoldMS))
		if hold == 0 {
			continue
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			continue
		}
		if _, err = tx.ExecContext(ctx, "SELECT 1 FROM inventory ORDER BY sku FOR UPDATE"); err == nil {
			// Let go soon after the fault is cleared, however long the hold is.
			for end := time.Now().Add(hold); time.Now().Before(end) && f.get(lockHoldMS) > 0 && sleep(ctx, 50*time.Millisecond); {
			}
		}
		_ = tx.Rollback()
	}
}

// Describe sends nothing: what there is depends on the sources.
func (e *exporter) Describe(chan<- *prometheus.Desc) {}

// Collect reads every source at once. One that fails gives no values, only a 0
// for lab_exporter_source_up: what was not read is not 0.
func (e *exporter) Collect(out chan<- prometheus.Metric) {
	type result struct {
		source  string
		metrics []metric
		err     error
	}
	results := make(chan result, len(e.sources))
	for source, read := range e.sources {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), sourceTimeout)
			defer cancel()
			metrics, err := read(ctx)
			results <- result{source, metrics, err}
		}()
	}
	for range e.sources {
		r := <-results
		up := 1.0
		if r.err != nil {
			up, r.metrics = 0, nil
		}
		for _, m := range append(r.metrics, metric{"lab_exporter_source_up", map[string]string{"source": r.source}, up}) {
			var names, values []string
			for name, value := range m.labels {
				names, values = append(names, name), append(values, value)
			}
			out <- prometheus.MustNewConstMetric(prometheus.NewDesc(m.name, "Read by the lab's exporter.", names, nil), prometheus.GaugeValue, m.value, values...)
		}
	}
}

func databaseMetrics(ctx context.Context, db *sql.DB) ([]metric, error) {
	var waiting, sessions float64
	err := db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE wait_event_type = 'Lock'), count(*) FROM pg_stat_activity WHERE datname = current_database()`).Scan(&waiting, &sessions)
	return []metric{{"pg_lock_wait_sessions", nil, waiting}, {"pg_stat_database_numbackends", nil, sessions}}, err
}

// lagMetrics is how many messages the consumer's group has yet to deal with.
func lagMetrics(ctx context.Context, client *kgo.Client) ([]metric, error) {
	end := kmsg.NewPtrListOffsetsRequest()
	endTopic, endPartition := kmsg.NewListOffsetsRequestTopic(), kmsg.NewListOffsetsRequestTopicPartition()
	endPartition.Timestamp = -1 // the next offset
	endTopic.Topic, endTopic.Partitions = fulfilTopic, append(endTopic.Partitions, endPartition)
	end.Topics = append(end.Topics, endTopic)
	ends, err := end.RequestWith(ctx, client)
	if err != nil {
		return nil, err
	}
	committed := kmsg.NewPtrOffsetFetchRequest()
	group, groupTopic := kmsg.NewOffsetFetchRequestGroup(), kmsg.NewOffsetFetchRequestGroupTopic()
	groupTopic.Topic, groupTopic.Partitions = fulfilTopic, []int32{0}
	group.Group, group.Topics = fulfilGroup, append(group.Topics, groupTopic)
	committed.Groups = append(committed.Groups, group)
	offsets, err := committed.RequestWith(ctx, client)
	if err != nil {
		return nil, err
	}
	if len(ends.Topics) != 1 || len(ends.Topics[0].Partitions) != 1 || len(offsets.Groups) != 1 ||
		len(offsets.Groups[0].Topics) != 1 || len(offsets.Groups[0].Topics[0].Partitions) != 1 {
		return nil, fmt.Errorf("the broker did not answer for %s", fulfilTopic)
	}
	last, done := ends.Topics[0].Partitions[0], offsets.Groups[0].Topics[0].Partitions[0]
	for _, code := range []int16{last.ErrorCode, offsets.Groups[0].ErrorCode, done.ErrorCode} {
		if err := kerr.ErrorForCode(code); err != nil {
			return nil, err
		}
	}
	// A group that has committed nothing (-1) has it all to do.
	lag := last.Offset - max(done.Offset, 0)
	return []metric{{"kafka_consumergroup_lag", map[string]string{"consumergroup": fulfilGroup, "topic": fulfilTopic, "partition": "0"}, float64(max(lag, 0))}}, nil
}

// kubernetesReader gets objects of the pod's own namespace with its own account.
func kubernetesReader(dir string) (func(ctx context.Context, path string, into any) error, error) {
	ca, err := os.ReadFile(dir + "/ca.crt")
	if err != nil {
		return nil, err
	}
	namespace, err := os.ReadFile(dir + "/namespace")
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("the service account has no usable CA")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}
	return func(ctx context.Context, path string, into any) error {
		token, err := os.ReadFile(dir + "/token") // it is replaced from time to time
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(path, "https://kubernetes.default.svc", strings.TrimSpace(string(namespace))), nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("the Kubernetes API answered %d", resp.StatusCode)
		}
		return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(into)
	}, nil
}

// workloadMetrics are those kube-state-metrics gives of Deployments and pods.
func workloadMetrics(ctx context.Context, get func(context.Context, string, any) error) ([]metric, error) {
	type meta struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	}
	var deployments struct {
		Items []struct {
			Metadata meta `json:"metadata"`
			Spec     struct {
				Replicas float64 `json:"replicas"`
			} `json:"spec"`
			Status struct {
				ReadyReplicas     float64 `json:"readyReplicas"`
				AvailableReplicas float64 `json:"availableReplicas"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := get(ctx, "%s/apis/apps/v1/namespaces/%s/deployments", &deployments); err != nil {
		return nil, err
	}
	var pods struct {
		Items []struct {
			Metadata meta `json:"metadata"`
			Status   struct {
				// StartTime is missing until a node has taken the pod.
				StartTime         *time.Time `json:"startTime"`
				ContainerStatuses []struct {
					Name         string  `json:"name"`
					RestartCount float64 `json:"restartCount"`
				} `json:"containerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := get(ctx, "%s/api/v1/namespaces/%s/pods", &pods); err != nil {
		return nil, err
	}
	var out []metric
	for _, d := range deployments.Items {
		labels := map[string]string{"namespace": d.Metadata.Namespace, "deployment": d.Metadata.Name}
		out = append(out, metric{"kube_deployment_spec_replicas", labels, d.Spec.Replicas}, metric{"kube_deployment_status_replicas_ready", labels, d.Status.ReadyReplicas},
			metric{"kube_deployment_status_replicas_available", labels, d.Status.AvailableReplicas})
	}
	for _, p := range pods.Items {
		if p.Status.StartTime != nil {
			out = append(out, metric{"kube_pod_start_time", map[string]string{"namespace": p.Metadata.Namespace, "pod": p.Metadata.Name}, float64(p.Status.StartTime.Unix())})
		}
		for _, c := range p.Status.ContainerStatuses {
			out = append(out, metric{"kube_pod_container_status_restarts_total", map[string]string{"namespace": p.Metadata.Namespace, "pod": p.Metadata.Name, "container": c.Name}, c.RestartCount})
		}
	}
	return out, nil
}
