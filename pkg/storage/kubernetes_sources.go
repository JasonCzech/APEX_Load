package storage

import (
	"database/sql"
	"errors"
	"regexp"
	"strings"

	"github.com/jasonczech/apexload/pkg/monitorprovider"
)

const (
	// KubernetesMaxNamespaces bounds a source's namespace allow-list.
	KubernetesMaxNamespaces = 20
	// KubernetesMaxEventsPerRun bounds the events one source keeps of a run.
	KubernetesMaxEventsPerRun = 500
	// KubernetesMaxRepeatsPerRun is how many events there may be for a repeat of
	// one seen before to be kept too, so that repeats leave room for others.
	KubernetesMaxRepeatsPerRun = KubernetesMaxEventsPerRun / 2
	// KubernetesRepeatedProperty marks an event that repeats an earlier one.
	KubernetesRepeatedProperty = "repeated"
)

var kubernetesNamespacePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// KubernetesSelection is what a kubernetes source reads from the registered
// cluster its connection ID names: the events of these namespaces and no
// others. The cluster gives only the address and its CA. The credential is the
// project's own, by the name of a project secret; the cluster's stored
// credential, which can change the cluster, is never used for a source.
type KubernetesSelection struct {
	ProjectID       string   `json:"project_id"`
	Namespaces      []string `json:"namespaces"`
	TokenSecretName string   `json:"token_secret_name"`
}

func (s KubernetesSelection) Validate() error {
	if strings.TrimSpace(s.ProjectID) == "" {
		return errors.New("Kubernetes selection requires a project")
	}
	if len(s.Namespaces) == 0 || len(s.Namespaces) > KubernetesMaxNamespaces {
		return errors.New("a Kubernetes source names 1-20 namespaces")
	}
	seen := map[string]bool{}
	for _, namespace := range s.Namespaces {
		if !kubernetesNamespacePattern.MatchString(namespace) || seen[namespace] {
			return errors.New("Kubernetes namespaces must be unique, valid names; there is no wildcard")
		}
		seen[namespace] = true
	}
	if name := s.TokenSecretName; name == "" || strings.TrimSpace(name) != name || len(name) > 128 || strings.ContainsAny(name, "\r\n\x00") {
		return errors.New("a Kubernetes source names the project secret that holds its service-account token")
	}
	return nil
}

func validateKubernetesMonitorSource(m MonitorSource, d monitorprovider.Descriptor) error {
	if m.ConnectionID == "" || m.Kubernetes == nil || m.Kubernetes.ProjectID != m.ProjectID || intervalOutside(m, d) || m.CredentialRef != "" || m.Destination != "" ||
		m.Elastic != nil || m.AppDynamics != nil || m.Prometheus != nil || m.Dynatrace != nil || m.ElasticQuery != nil || m.LogAnalytics != nil || m.ExecutorMode != "direct" {
		return errors.New("invalid Kubernetes monitor source")
	}
	return m.Kubernetes.Validate()
}

func validateKubernetesSourceTx(tx *storeTx, m *MonitorSource) error {
	reason, err := kubernetesClusterReasonTx(tx, m.ConnectionID)
	if err == nil && reason != "" {
		err = errors.New("a Kubernetes source needs a cluster an administrator registered with its API server address")
	}
	return err
}

// kubernetesClusterReasonTx is why a source cannot read a cluster, or "". The
// controller's own in-cluster connection carries no address to read.
func kubernetesClusterReasonTx(tx *storeTx, id string) (string, error) {
	var kind string
	err := tx.QueryRow(`SELECT kind FROM cluster_connections WHERE id=?`, id).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "connection_deleted", nil
	}
	if err != nil {
		return "", err
	}
	if kind == ClusterKindInCluster {
		return "connection_source_mismatch", nil
	}
	return "", nil
}
