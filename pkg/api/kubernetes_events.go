package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/collectoragent"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/kubeops"
	"github.com/jasonczech/apexload/pkg/monitorprovider"
	"github.com/jasonczech/apexload/pkg/storage"
)

// The kubernetes source: events of named namespaces, as evidence of when a
// cluster evicted, ran out of memory, could not schedule, lost a node or
// rolled something out. docs/OBSERVABILITY_INTEGRATIONS.md has its design.

const (
	kubernetesCoveragePrefix = "events:"
	// kubernetesNodeNamespace is where a cluster records its nodes' events.
	kubernetesNodeNamespace = "default"
	// kubernetesEventOverlap re-reads what the last poll may have missed:
	// events are written after they happen, and one of scaling becomes one of a
	// rollout when another replica set is scaled within its span.
	kubernetesEventOverlap = kubernetesRolloutSpan + 2*time.Minute
	// kubernetesEventPages bounds the pages (of 500) read of a namespace.
	kubernetesEventPages = 10
	// kubernetesRolloutSpan is how near a Deployment's replica sets are scaled
	// to one another in one rollout.
	kubernetesRolloutSpan = 10 * time.Minute
	// kubernetesEventRetention is how long an API server keeps an event unless
	// its cluster says otherwise.
	kubernetesEventRetention = time.Hour
	// maxKubernetesTokenBytes bounds a service-account token.
	maxKubernetesTokenBytes = 16 << 10
)

var kubernetesTruncated = fmt.Sprintf("only the first %d pages of events were read", kubernetesEventPages)

// Types a kept event is archived under (Properties["event_type"]).
const (
	kubernetesEviction      = "EVICTION"
	kubernetesOOM           = "OOM"
	kubernetesScheduling    = "SCHEDULING"
	kubernetesNodeCondition = "NODE_CONDITION"
	kubernetesRollout       = "ROLLOUT"
	kubernetesRollback      = "ROLLBACK"
	kubernetesScaling       = "SCALING"
)

// kubernetesReasons are the event reasons kept; every other is dropped where it
// is read. A container killed for its memory has no event of its own.
var kubernetesReasons = map[string]string{
	"Evicted": kubernetesEviction, "Preempted": kubernetesEviction, "TaintManagerEviction": kubernetesEviction,
	"OOMKilling": kubernetesOOM, "SystemOOM": kubernetesOOM,
	"FailedScheduling": kubernetesScheduling,
	"NodeNotReady":     kubernetesNodeCondition, "NodeNotSchedulable": kubernetesNodeCondition, "NodeHasInsufficientMemory": kubernetesNodeCondition,
	"NodeHasDiskPressure": kubernetesNodeCondition, "NodeHasInsufficientPID": kubernetesNodeCondition, "EvictionThresholdMet": kubernetesNodeCondition, "Rebooted": kubernetesNodeCondition,
	"ScalingReplicaSet": kubernetesScaling, "SuccessfulRescale": kubernetesScaling, "TriggeredScaleUp": kubernetesScaling, "DeploymentRollback": kubernetesRollback,
}

var kubernetesReplicaSetPattern = regexp.MustCompile(`replica set "?([a-z0-9][-a-z0-9.]{0,252})`)

// kubernetesObjectKeys are the dimensions that name the object of an event.
var kubernetesObjectKeys = map[string]string{
	"Pod": "k8s.pod.name", "Node": "k8s.node.name", "Deployment": "k8s.deployment.name", "StatefulSet": "k8s.statefulset.name", "DaemonSet": "k8s.daemonset.name",
}

func kubernetesQueryWindow(job storage.RunMonitorJob, now time.Time) (time.Time, time.Time) {
	from, to := job.StartedAt.UTC(), now.UTC()
	if !job.QueryUntilUTC.IsZero() {
		return job.QueryFromUTC, job.QueryUntilUTC
	}
	if start := job.QueryWatermark.UTC().Add(-kubernetesEventOverlap); !job.QueryWatermark.IsZero() && start.After(from) {
		from = start
	}
	if job.LoadEndedAt != nil && to.After(*job.LoadEndedAt) {
		to = job.LoadEndedAt.UTC()
	}
	return from, to
}

// kubernetesDiagnostics keeps the events of the listed reasons that happened in
// [from, to), as evidence without their messages. An event object counts its
// repeats, so only its first and latest times are known.
func kubernetesDiagnostics(records []kubeops.EventRecord, namespace string, from, to time.Time) []monitorprovider.Diagnostic {
	replicaSets := map[string]map[string]time.Time{}
	replicaSet := func(r kubeops.EventRecord) string {
		if match := kubernetesReplicaSetPattern.FindStringSubmatch(r.Message); r.Reason == "ScalingReplicaSet" && match != nil {
			return match[1]
		}
		return ""
	}
	for _, r := range records {
		if name := replicaSet(r); name != "" {
			if replicaSets[r.Name] == nil {
				replicaSets[r.Name] = map[string]time.Time{}
			}
			if r.Last.After(replicaSets[r.Name][name]) {
				replicaSets[r.Name][name] = r.Last
			}
		}
	}
	var out []monitorprovider.Diagnostic
	for _, r := range records {
		kind, kept := kubernetesReasons[r.Reason]
		if !kept || r.UID == "" || r.Name == "" || r.First.IsZero() || r.Reason == "TaintManagerEviction" && strings.HasPrefix(r.Message, "Cancel") {
			continue
		}
		if own := replicaSet(r); own != "" {
			// A rollout moves pods from one replica set to another; an
			// autoscaler or a person resizes the one there is.
			for name, at := range replicaSets[r.Name] {
				if name != own && at.Sub(r.Last).Abs() <= kubernetesRolloutSpan {
					kind = kubernetesRollout
				}
			}
		}
		object := r.Name
		properties := map[string]string{"event_type": kind, "reason": r.Reason, "object_kind": r.Kind}
		if r.Kind != "Node" {
			object = namespace + "/" + r.Name
			properties["k8s.namespace.name"] = namespace
			if r.Host != "" && r.Kind == "Pod" {
				properties["k8s.node.name"] = r.Host
			}
		}
		if key := kubernetesObjectKeys[r.Kind]; key != "" {
			properties[key] = r.Name
		}
		at := []time.Time{r.First}
		if r.Last.After(r.First) {
			at = append(at, r.Last)
		}
		for i, t := range at {
			if i == 1 {
				properties = maps.Clone(properties)
				properties[storage.KubernetesRepeatedProperty] = "true"
			}
			if t.Before(from) || !t.Before(to) {
				continue
			}
			d := monitorprovider.Diagnostic{
				ID: r.UID + "@" + strconv.FormatInt(t.UnixMilli(), 10), Kind: "event", Provider: monitorprovider.ProviderKubernetes, ApplicationID: namespace,
				Severity: strings.ToLower(r.Type), Summary: r.Reason + ": " + r.Kind + " " + object, TimestampUTC: t.UTC(),
				EntityIDs: map[string]string{"object": object}, Properties: properties,
			}
			if d.Validate() == nil {
				out = append(out, d)
			}
		}
	}
	return out
}

// kubernetesRequestTimeout is a variable so tests can reach it.
var kubernetesRequestTimeout = 10 * time.Second

// kubernetesClient reads the source's cluster with the project's own token.
// The cluster registration, which only an administrator can change, gives the
// address and its CA as they are now; connections to it are checked by the
// guard every registered cluster's are. call, when there is one, is asked before
// every request.
func (s *Server) kubernetesClient(ctx context.Context, source storage.MonitorSource, call func() error) (*kubeops.Client, error) {
	if source.Kubernetes == nil || s.clusterStore == nil {
		return nil, errors.New("Kubernetes cluster connections are unavailable")
	}
	connection, err := s.clusterStore.GetClusterConnection(source.ConnectionID)
	if err != nil || connection == nil || connection.Kind == storage.ClusterKindInCluster {
		return nil, errors.New("the registered cluster is gone or has no API server address")
	}
	token, err := kubernetesToken(ctx, s.runner.secretResolverForProject(source.ProjectID), source.Kubernetes.TokenSecretName)
	if err != nil {
		return nil, err
	}
	client, err := kubeops.NewRemoteClient(kubeops.Config{
		Namespace: source.Kubernetes.Namespaces[0], APIServerURL: connection.APIServerURL, CAPEM: connection.CACertificatePEM, TLSMode: connection.TLSMode,
		TokenSource: kubernetesTokenSource{StaticTokenSource: kubeops.StaticTokenSource{Value: token}, call: call}, DialGuard: s.clusterDialGuard(), RequestTimeout: kubernetesRequestTimeout,
	})
	if err != nil {
		return nil, errors.New("the registered cluster's address or certificate is not usable")
	}
	return client, nil
}

// kubernetesTokenSource gives the token to each request, a repeated one
// included, so that is where they are counted.
type kubernetesTokenSource struct {
	kubeops.StaticTokenSource
	call func() error
}

func (t kubernetesTokenSource) Token(ctx context.Context) (string, error) {
	if t.call != nil {
		if err := t.call(); err != nil {
			return "", err
		}
	}
	return t.StaticTokenSource.Token(ctx)
}

func kubernetesToken(ctx context.Context, resolver engine.SecretResolver, name string) (string, error) {
	token, found := engine.ResolveSecret(ctx, resolver, name)
	token = strings.TrimSpace(token)
	if !found || token == "" || len(token) > maxKubernetesTokenBytes || strings.ContainsAny(token, " \t\r\n\x00") {
		return "", errors.New("the Kubernetes token's project secret is unavailable or not a token")
	}
	return token, nil
}

// kubernetesFailure says why a namespace could not be read, without the API
// server's own text.
func kubernetesFailure(err error) string {
	var status *kubeops.KubernetesAPIError
	switch {
	case kubeops.IsForbidden(err):
		return "the token may not list events in this namespace"
	case errors.As(err, &status):
		return fmt.Sprintf("the Kubernetes API answered HTTP %d", status.StatusCode)
	case errors.Is(err, context.DeadlineExceeded):
		return "the Kubernetes API did not answer in time"
	}
	return "the Kubernetes API could not be read"
}

// listKubernetesEvents reads a namespace's events, with those read before an
// error. truncated says that there were more pages than are read.
func listKubernetesEvents(ctx context.Context, client *kubeops.Client, namespace string) (records []kubeops.EventRecord, truncated bool, err error) {
	next := ""
	for range kubernetesEventPages {
		var batch []kubeops.EventRecord
		if batch, next, err = client.ListEvents(ctx, namespace, next); err != nil {
			return records, false, err
		}
		if records = append(records, batch...); next == "" {
			return records, false, nil
		}
	}
	return records, true, nil
}

// readKubernetesEvents reads each allowed namespace. One that fails is
// unavailable and leaves the others' events.
func (s *Server) readKubernetesEvents(ctx context.Context, source storage.MonitorSource, from, to time.Time) ([]monitorprovider.Diagnostic, map[string]monitorprovider.Coverage) {
	coverage := map[string]monitorprovider.Coverage{}
	client, clientErr := s.kubernetesClient(ctx, source, nil)
	var evidence []monitorprovider.Diagnostic
	for _, namespace := range source.Kubernetes.Namespaces {
		row := monitorprovider.Coverage{Status: "complete", From: from, To: to}
		var records []kubeops.EventRecord
		err := clientErr
		if err == nil {
			if records, row.Truncated, err = listKubernetesEvents(ctx, client, namespace); row.Truncated {
				row.Status, row.Message = "partial", kubernetesTruncated
			}
		}
		if err != nil {
			row.Status, row.Message = "unavailable", kubernetesFailure(err)
			if clientErr != nil {
				row.Message = clientErr.Error()
			}
		}
		kept := kubernetesDiagnostics(records, namespace, from, to)
		row.Evidence = len(kept)
		evidence = append(evidence, kept...)
		coverage[kubernetesCoveragePrefix+namespace] = row
	}
	slices.SortStableFunc(evidence, func(a, b monitorprovider.Diagnostic) int {
		if order := a.TimestampUTC.Compare(b.TimestampUTC); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	return evidence, coverage
}

func (s *Server) collectDirectKubernetes(parent context.Context, job storage.RunMonitorJob) {
	term, err := s.runner.captureExecutionLeaseTerm()
	if err != nil || job.Source.Kubernetes == nil {
		return
	}
	ctx, cancel := s.runner.executionOperationContext(parent)
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	from, to := kubernetesQueryWindow(job, time.Now())
	if !to.After(from) {
		return
	}
	evidence, coverage := s.readKubernetesEvents(ctx, job.Source, from, to)
	if !s.runner.executionLeaseTermCurrent(term) {
		return
	}
	ingestCtx, ingestCancel := s.runner.executionOperationContext(parent)
	defer ingestCancel()
	result := providerCollectionResult{Evidence: evidence, Coverage: coverage, Progress: monitorprovider.QueryProgress{TotalQueries: 1, NextQuery: 1, Complete: true}}
	for sequence := job.NextSequence; ; sequence++ {
		payload, _, n, err := boundedProviderMonitorBatch(result, job, from, to)
		if err != nil || s.ingestKubernetesBatch(ingestCtx, job, sequence, payload, term) != nil {
			return
		}
		if result.Evidence = result.Evidence[n:]; len(result.Evidence) == 0 {
			return
		}
	}
}

// ingestKubernetesBatch accepts only events of the namespaces and reasons the
// frozen selection allows.
func (s *Server) ingestKubernetesBatch(ctx context.Context, job storage.RunMonitorJob, sequence int64, batch storage.ProviderMonitorBatch, term executionLeaseTerm) error {
	if job.Source.Kubernetes == nil || job.Source.ExecutorMode != "direct" || sequence < 0 || len(batch.Points) != 0 || len(batch.Topology) != 0 || len(batch.Evidence) > 50 || len(batch.Coverage) > storage.KubernetesMaxNamespaces {
		return errors.New("invalid Kubernetes provider batch")
	}
	now := time.Now().UTC()
	from, to := batch.QueryFromUTC, batch.QueryUntilUTC
	if from.IsZero() || !to.After(from) || from.Before(job.StartedAt) || to.After(now.Add(time.Minute)) || job.LoadEndedAt != nil && to.After(*job.LoadEndedAt) {
		return errors.New("invalid Kubernetes query window")
	}
	for i, d := range batch.Evidence {
		if d.Validate() != nil || d.Kind != "event" || d.Provider != monitorprovider.ProviderKubernetes || !slices.Contains(job.Source.Kubernetes.Namespaces, d.ApplicationID) ||
			kubernetesReasons[d.Properties["reason"]] == "" || d.TimestampUTC.Before(from) || !d.TimestampUTC.Before(to) {
			return errors.New("event differs from the approved Kubernetes selection")
		}
		batch.Evidence[i].ReceivedAt = time.Time{}
	}
	for key := range batch.Coverage {
		if !slices.Contains(job.Source.Kubernetes.Namespaces, strings.TrimPrefix(key, kubernetesCoveragePrefix)) {
			return errors.New("invalid Kubernetes coverage")
		}
	}
	batch.Provider = monitorprovider.ProviderKubernetes
	return s.persistProviderBatch(ctx, job, sequence, batch, term, now)
}

func populateKubernetesGrant(*Server, context.Context, *collectoragent.RunJob, storage.RunMonitorJob) error {
	return errors.New("Kubernetes event sources run in the controller")
}

func validateKubernetesSubmission(collectoragent.RunJob, storage.RunMonitorJob, string, collectoragent.RunSampleBatch) (int, string) {
	return 403, "Kubernetes event sources run in the controller"
}

// validatePreparedKubernetes confirms a required source's cluster is
// registered and its token resolves, without contacting the cluster.
func (tr *TestRunner) validatePreparedKubernetes(ctx context.Context, source storage.MonitorSource, project string) error {
	clusters, ok := tr.testStore.(interface {
		GetClusterConnection(string) (*storage.ClusterConnection, error)
	})
	if !ok || source.Kubernetes == nil {
		return errors.New("Kubernetes cluster connection storage unavailable")
	}
	if connection, err := clusters.GetClusterConnection(source.ConnectionID); err != nil || connection == nil || connection.Kind == storage.ClusterKindInCluster {
		return errors.New("required Kubernetes source's cluster is not registered")
	}
	_, err := kubernetesToken(ctx, tr.secretResolverForProject(project), source.Kubernetes.TokenSecretName)
	return err
}
