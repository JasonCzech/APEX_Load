package prometheus

import (
	"context"
	"testing"

	"github.com/jasonczech/apexload/pkg/netpolicy/netpolicytest"
)

func TestClientThroughIntegrationProxy(t *testing.T) {
	netpolicytest.CheckClient(t, "prometheus", func(t *testing.T, host string) error {
		client, err := NewClient(Config{Endpoint: "https://" + host, AuthType: AuthBearer}, Credentials{Token: "token"})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		_, err = client.query(context.Background(), "/api/v1/labels", nil)
		return err
	}, ".corp.test")
}
