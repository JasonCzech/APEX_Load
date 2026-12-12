package api

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jasonczech/apexload/pkg/kubeops"
)

type generatorScaleLimitReader interface {
	StatefulSetAutoscalingLimit(context.Context, string, string) (kubeops.StatefulSetAutoscalingLimit, error)
}

type generatorScaleLimitCache struct {
	namespace, workload string
	value               kubeops.StatefulSetAutoscalingLimit
	expiresAt           time.Time
	err                 error
	inFlight            chan struct{}
}

// cachedGeneratorScaleLimitError reports the failure the cached scale-limit
// read recorded, while that failure is still the cached answer.
func (s *Server) cachedGeneratorScaleLimitError() error {
	if s == nil {
		return nil
	}
	ns, name := s.generatorScaleLimitKey()
	s.kubeScaleLimitMu.Lock()
	defer s.kubeScaleLimitMu.Unlock()
	cached := s.kubeScaleLimitCache
	if cached.err == nil || cached.namespace != ns || cached.workload != name || !time.Now().Before(cached.expiresAt) {
		return nil
	}
	return cached.err
}

// generatorScaleLimitKey names the StatefulSet whose autoscaler bounds this
// replica's generator inventory reads.
func (s *Server) generatorScaleLimitKey() (namespace, workload string) {
	slot := 0
	if s.scaleOutEnabled && s.runner != nil && s.isExecutionLeader() {
		slot = s.runner.runnerExecutionSlot()
	}
	return s.k8sRestart.Namespace, s.generatorStatefulSetForSlot(slot)
}

// Cache success and unknown results; concurrent inventory requests share one
// bounded probe. Readiness and termination detection do not call this reader.
func (s *Server) cachedGeneratorScaleLimit(ctx context.Context) kubeops.StatefulSetAutoscalingLimit {
	reader, ok := s.kubeRestarter.(generatorScaleLimitReader)
	if !ok {
		return kubeops.StatefulSetAutoscalingLimit{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ns, name := s.generatorScaleLimitKey()
	for {
		s.kubeScaleLimitMu.Lock()
		cached := s.kubeScaleLimitCache
		if cached.namespace == ns && cached.workload == name && time.Now().Before(cached.expiresAt) {
			s.kubeScaleLimitMu.Unlock()
			return cached.value
		}
		if cached.inFlight != nil {
			s.kubeScaleLimitMu.Unlock()
			select {
			case <-cached.inFlight:
				continue
			case <-ctx.Done():
				return kubeops.StatefulSetAutoscalingLimit{}
			}
		}
		wait := make(chan struct{})
		s.kubeScaleLimitCache.inFlight = wait
		s.kubeScaleLimitMu.Unlock()
		return s.probeGeneratorScaleLimit(ctx, reader, ns, name, wait)
	}
}

// probeGeneratorScaleLimit runs the one in-flight read and always releases
// wait, even if the reader panics (a recovered panic must not leave every
// later inventory read blocked on a probe that will never finish).
func (s *Server) probeGeneratorScaleLimit(ctx context.Context, reader generatorScaleLimitReader, ns, name string, wait chan struct{}) (value kubeops.StatefulSetAutoscalingLimit) {
	recorded := false
	defer func() {
		if recorded {
			return
		}
		s.kubeScaleLimitMu.Lock()
		if s.kubeScaleLimitCache.inFlight == wait {
			s.kubeScaleLimitCache.inFlight = nil
		}
		close(wait)
		s.kubeScaleLimitMu.Unlock()
	}()
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	value, err := reader.StatefulSetAutoscalingLimit(probe, ns, name)
	cancel()
	ttl := generatorPodInventoryCacheTTL
	if err != nil {
		value = kubeops.StatefulSetAutoscalingLimit{}
		ttl = generatorPodInventoryFailureCacheTTL
	}
	s.kubeScaleLimitMu.Lock()
	// A caller cancellation is not evidence that the Kubernetes API failed.
	if ctx.Err() == nil {
		s.kubeScaleLimitCache = generatorScaleLimitCache{namespace: ns, workload: name, value: value, expiresAt: time.Now().Add(ttl), err: err}
	} else {
		s.kubeScaleLimitCache.inFlight = nil
	}
	recorded = true
	close(wait)
	s.kubeScaleLimitMu.Unlock()
	return value
}

func attachGeneratorScaleLimit(placement *GeneratorPodPlacement, pods []KubePodRef, limit kubeops.StatefulSetAutoscalingLimit) {
	if placement != nil {
		placement.scaleLimit = kubeops.StatefulSetAutoscalingLimit{}
	}
	if placement == nil || limit.WorkloadUID == "" || limit.Namespace != placement.Namespace || limit.MaximumReplicas <= 0 {
		return
	}
	for _, pod := range pods {
		if pod.UID != placement.UID || pod.Name != placement.Name || pod.Namespace != placement.Namespace {
			continue
		}
		if pod.StatefulSetUID != limit.WorkloadUID || pod.StatefulSetName != limit.Workload {
			return
		}
		ordinal, err := strconv.Atoi(strings.TrimPrefix(pod.Name, limit.Workload+"-"))
		if err != nil || ordinal < 0 || ordinal >= limit.MaximumReplicas || pod.Name != limit.Workload+"-"+strconv.Itoa(ordinal) {
			return
		}
		placement.scaleLimit = limit
		return
	}
}
