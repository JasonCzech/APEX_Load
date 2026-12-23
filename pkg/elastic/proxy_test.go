package elastic

import (
	"context"
	"net/http"
	"testing"

	"github.com/jasonczech/apexload/pkg/netpolicy/netpolicytest"
)

func TestClientThroughIntegrationProxy(t *testing.T) {
	netpolicytest.CheckClient(t, "elastic", func(t *testing.T, host string) error {
		client, err := NewClient(Config{Endpoint: "https://" + host, AuthType: AuthBasic}, Credentials{Username: "user", Password: "pass"})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		return client.request(context.Background(), http.MethodGet, "/", nil, nil)
	}, ".corp.test")
}
