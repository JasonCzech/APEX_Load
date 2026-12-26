package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http/httptrace"
	"sync/atomic"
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

// kubernetesEnrichmentTimeouts are the namespaces that may time out before the
// cluster itself is taken to be the slow one: the time is the other sources' too.
const kubernetesEnrichmentTimeouts = 2

var errKubernetesCalls = errors.New("the requests allowed for clusters were used")

const kubernetesOutOfTime = "the enrichment's time ran out"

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
	// Only a cluster that was read to the end can be said to hold nothing older.
	unread := err != nil || listing.err != nil || listing.missing != ""
	if held := !listing.oldest.IsZero() && !listing.oldest.After(pull.Window); !unread && !held && time.Since(pull.Window) > kubernetesEventRetention {
		answer.Missing = "clusters keep events for about an hour, and this one holds none as old as some of these times"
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
		if ctx.Err() != nil {
			listing.missing = kubernetesOutOfTime
			return listing, ctx.Err()
		}
		listing.err = err
		return listing, nil
	}
	names := job.Source.Kubernetes.Namespaces
	var gaps kubernetesGaps
	read, stop, timeouts := false, false, 0
	for i, name := range names {
		var connected atomic.Bool
		traced := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
		records, truncated, err := listKubernetesEvents(traced, client, name)
		for _, r := range records {
			if !r.Last.IsZero() && (listing.oldest.IsZero() || r.Last.Before(listing.oldest)) {
				listing.oldest = r.Last
			}
		}
		listing.namespaces = append(listing.namespaces, kubernetesNamespaceEvents{name: name, records: records})
		read = read || err == nil || len(records) > 0
		if errors.Is(err, context.DeadlineExceeded) {
			timeouts++
		}
		// What ends the enrichment, or the reading of this cluster, leaves this
		// namespace and those after it.
		var answered *kubeops.KubernetesAPIError
		switch {
		case err == nil && truncated:
			gaps.add(name, kubernetesTruncated)
		case err == nil:
		case errors.Is(err, errEnrichmentCalls):
			listing.missing = gaps.stopped(err.Error(), names, i)
			return listing, err
		case ctx.Err() != nil:
			listing.missing = gaps.stopped(kubernetesOutOfTime, names, i)
			return listing, ctx.Err()
		case errors.Is(err, errKubernetesCalls):
			stop, listing.missing = true, gaps.stopped(err.Error(), names, i)
		case !errors.As(err, &answered) && !connected.Load(), timeouts >= kubernetesEnrichmentTimeouts:
			// A cluster that cannot be reached is not tried for every namespace.
			stop, listing.missing = true, gaps.stopped(kubernetesFailure(err), names, i)
		default:
			gaps.add(name, kubernetesFailure(err))
		}
		if stop {
			break
		}
	}
	if !stop {
		listing.missing = gaps.text(len(names))
	}
	if !read {
		listing.err, listing.missing = errors.New(cmp.Or(listing.missing, "no namespace could be read")), ""
	}
	return listing, nil
}

// kubernetesGaps are the namespaces of one source that were not read in full.
type kubernetesGaps struct {
	count int
	// name and reason are the first one's.
	name, reason string
}

func (g *kubernetesGaps) add(name, reason string) {
	if g.count++; g.count == 1 {
		g.name, g.reason = name, reason
	}
}

func (g kubernetesGaps) text(of int) string {
	switch g.count {
	case 0:
		return ""
	case 1:
		return "namespace " + g.name + ": " + g.reason
	}
	return g.withFirst(fmt.Sprintf("%d of %d namespaces were not read in full", g.count, of))
}

// withFirst adds the first gap to a reason, without what caused it when that
// would be cut off.
func (g kubernetesGaps) withFirst(text string) string {
	text += ", the first " + g.name
	if full := text + ": " + g.reason; len(full) <= rcaEnrichmentReasonBytes {
		return full
	}
	return text
}

// stopped says why the reading ended at names[at], and how many namespaces
// that and the earlier gaps leave.
func (g kubernetesGaps) stopped(why string, names []string, at int) string {
	left := len(names) - at
	if g.count == 0 && left == 1 {
		return "namespace " + names[at] + ": " + why
	}
	text := fmt.Sprintf("%s: %d of %d namespaces were not read in full", why, g.count+left, len(names))
	if g.count > 0 && g.reason != why {
		return g.withFirst(text)
	}
	return text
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
