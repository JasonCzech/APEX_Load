package dynatrace

import (
	"context"
	"net/http"
	"testing"

	"github.com/jasonczech/apexload/pkg/netpolicy/netpolicytest"
)

func TestClientThroughIntegrationProxy(t *testing.T) {
	netpolicytest.CheckClient(t, "dynatrace", func(t *testing.T, host string) error {
		client, err := NewClient(Config{EnvironmentURL: "https://" + host}, Credentials{EnvironmentToken: "token"})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		_, err = client.request(context.Background(), false, http.MethodGet, "/api/v2/metrics", nil, nil)
		return err
	}, ".live.dynatrace.com")
}
