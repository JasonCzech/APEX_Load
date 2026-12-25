package api

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/jasonczech/apexload/pkg/kubeops"
	"github.com/jasonczech/apexload/pkg/storage"
)

// What a cluster recorded about the times of a run's changes: events written or
// repeated after the last poll that could see them, and those of polls that
// failed. The API lists what the cluster still holds and has no filter by
// time, so each source is listed once for all the windows.

// kubernetesEnrichmentCalls are the enrichment's requests that clusters may
// take together, so that one of many namespaces leaves the others some.
const kubernetesEnrichmentCalls = 10

var errKubernetesCalls = errors.New("the requests allowed for clusters were used")

// kubernetesListings are what an enrichment read of each source's cluster.
type kubernetesListings struct {
	calls   int
	sources map[string]*kubernetesListing
}

type kubernetesListing struct {
	namespaces []kubernetesNamespaceEvents
	// missing is why some namespaces were not read in full, and err why none
	// was read at all.
	missing string
	err     error
	// oldest is when the oldest event the cluster still holds last happened.
	oldest time.Time
}

type kubernetesNamespaceEvents struct {
	name    string
	records []kubeops.EventRecord
}

// pullKubernetesDiagnostics answers with the events of one window, kept as the
// live source keeps them.
func (s *Server) pullKubernetesDiagnostics(ctx context.Context, job storage.RunMonitorJob, pull providerPull) (providerAnswer, error) {
	listing, err := s.listKubernetesSource(ctx, job, pull)
	if listing == nil {
		return providerAnswer{}, err
	}
	answer := providerAnswer{Missing: listing.missing}
	for _, namespace := range listing.namespaces {
		answer.Diagnostics = append(answer.Diagnostics, kubernetesDiagnostics(namespace.records, namespace.name, pull.From, pull.To)...)
	}
	if held := !listing.oldest.IsZero() && !listing.oldest.After(pull.From); !held && time.Since(pull.From) > kubernetesEventRetention {
		answer.Missing = cmp.Or(answer.Missing, "clusters keep events for about an hour, and this one holds none as old as some of these times")
	}
	return answer, cmp.Or(err, listing.err)
}

// listKubernetesSource lists a source's namespaces, or returns what an earlier
// window's question listed. Its error ends the enrichment: no request may be
// made any more.
func (s *Server) listKubernetesSource(ctx context.Context, job storage.RunMonitorJob, pull providerPull) (*kubernetesListing, error) {
	if listing := pull.Kubernetes.sources[job.Source.ID]; listing != nil {
		return listing, nil
	}
	if pull.Kubernetes.sources == nil {
		pull.Kubernetes.sources = map[string]*kubernetesListing{}
	}
	listing := &kubernetesListing{}
	pull.Kubernetes.sources[job.Source.ID] = listing
	if s.kubernetesClusterChanged(job) {
		listing.err = errors.New("its cluster registration was changed after the run or could not be read")
		return listing, nil
	}
	client, err := s.kubernetesClient(ctx, job.Source, func() error {
		if pull.Kubernetes.calls >= kubernetesEnrichmentCalls {
			return errKubernetesCalls
		}
		if err := pull.Call(); err != nil {
			return err
		}
		pull.Kubernetes.calls++
		return nil
	})
	if err != nil {
		listing.err = err
		return listing, nil
	}
	read := false
	for _, name := range job.Source.Kubernetes.Namespaces {
		records, truncated, err := listKubernetesEvents(ctx, client, name)
		for _, r := range records {
			if !r.Last.IsZero() && (listing.oldest.IsZero() || r.Last.Before(listing.oldest)) {
				listing.oldest = r.Last
			}
		}
		listing.namespaces = append(listing.namespaces, kubernetesNamespaceEvents{name: name, records: records})
		read = read || err == nil || len(records) > 0
		if errors.Is(err, errEnrichmentCalls) || ctx.Err() != nil {
			return listing, cmp.Or(err, ctx.Err())
		}
		var reason string
		switch {
		case errors.Is(err, errKubernetesCalls):
			reason = err.Error()
		case err != nil:
			reason = kubernetesFailure(err)
		case truncated:
			reason = kubernetesTruncated
		}
		if reason != "" {
			listing.missing = cmp.Or(listing.missing, "namespace "+name+": "+reason)
		}
		var answered *kubeops.KubernetesAPIError
		if err != nil && !errors.As(err, &answered) {
			// A cluster that cannot be reached is not tried for every namespace.
			break
		}
	}
	if !read {
		listing.err, listing.missing = errors.New(cmp.Or(listing.missing, "no namespace could be read")), ""
	}
	return listing, nil
}

// kubernetesClusterChanged reports whether the registration may name another
// cluster than the one the run was monitored with.
func (s *Server) kubernetesClusterChanged(job storage.RunMonitorJob) bool {
	if s.clusterStore == nil {
		return false // kubernetesClient says so
	}
	connection, err := s.clusterStore.GetClusterConnection(job.Source.ConnectionID)
	if err != nil || connection == nil {
		return true
	}
	until := job.StartedAt
	if job.LoadEndedAt != nil {
		until = *job.LoadEndedAt
	}
	return connection.UpdatedAt.After(until)
}
