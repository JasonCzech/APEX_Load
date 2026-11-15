package engine

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	_ "github.com/jasonczech/apexload/pkg/protocol/java_http"
	_ "github.com/jasonczech/apexload/pkg/protocol/soap"
)

// The engine accepts sampled exchange capture for exactly the protocols
// script validation and the runtime override editors offer it for
// (dsl.MessageDetailCaptureSupported), and each of them is a registered,
// runnable protocol.
func TestMessageDetailRuntimeSupportMatchesSharedCapability(t *testing.T) {
	for _, name := range []string{"http", "http/1.1", "http/2", "http/3", "soap", "java_http", "https", "web", "web_http", "websocket", "grpc", "browser", "kafka", "jms-solace", "eventhubs", "database", "network", "appium", "java_vuser"} {
		script := &dsl.Script{Protocol: name}
		script.Config.Results.MessageDetail = &dsl.MessageDetailConfig{Mode: "sampled"}
		engineAccepts := validateMessageDetailRuntimeSupport(script) == nil
		if engineAccepts != dsl.MessageDetailCaptureSupported(name) {
			t.Errorf("%s: engine accepts sampled capture %v, shared capability says %v", name, engineAccepts, !engineAccepts)
		}
		if engineAccepts {
			if _, err := protocol.Get(name); err != nil {
				t.Errorf("%s: offered exchange capture but not runnable: %v", name, err)
			}
		}
	}
}
