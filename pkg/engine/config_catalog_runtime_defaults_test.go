package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol/appium"
	"github.com/jasonczech/apexload/pkg/protocol/database"
	"github.com/jasonczech/apexload/pkg/protocol/eventhubs"
	grpcproto "github.com/jasonczech/apexload/pkg/protocol/grpc"
	"github.com/jasonczech/apexload/pkg/protocol/java_vuser"
	"github.com/jasonczech/apexload/pkg/protocol/jms"
	"github.com/jasonczech/apexload/pkg/protocol/kafka"
	"github.com/jasonczech/apexload/pkg/protocol/network"
	wsproto "github.com/jasonczech/apexload/pkg/protocol/websocket"
)

func catalogDefaultMS(d time.Duration) int { return int(d / time.Millisecond) }

// The catalog Default of a native-protocol field is what the adapter runs with
// when no layer sets it (the value GET /api/v1/dsl/config-catalog documents and
// the override editors show as inherited). nil means unset is a behaviour no
// value states: no limit, the client or driver's own default, or a choice made
// from other fields.
func TestConfigCatalogNativeProtocolDefaultsMatchAdapters(t *testing.T) {
	for _, tc := range []struct {
		path string
		want any
	}{
		{"config.websocket.callback_interval_ms", catalogDefaultMS(wsproto.DefaultCallbackInterval)},
		{"config.websocket.read_timeout_ms", catalogDefaultMS(wsproto.DefaultReadTimeout)},
		{"config.websocket.write_timeout_ms", catalogDefaultMS(wsproto.DefaultWriteTimeout)},
		{"config.websocket.max_message_size", int(wsproto.DefaultMaxMessageSize)},
		// GRPCConfig.UseReflection is a plain bool the adapter reads as off when absent.
		{"config.grpc.use_reflection", false},
		{"config.grpc.max_recv_msg_size", dsl.MaxGRPCStreamBytes},
		{"config.grpc.timeout_ms", catalogDefaultMS(grpcproto.DefaultCallTimeout)},
		// The harness sets no startup bound when the value is 0 or absent.
		{"config.java_vuser.startup_timeout_ms", nil},
		{"config.java_vuser.action_timeout_ms", catalogDefaultMS(java_vuser.DefaultActionTimeout)},
		// Pool limits apply only when set (> 0); unset keeps database/sql's own.
		{"config.database.max_open_conns", nil},
		{"config.database.max_idle_conns", nil},
		{"config.database.conn_max_lifetime_ms", nil},
		{"config.database.max_rows", database.DefaultMaxRows},
		{"config.database.query_timeout_ms", catalogDefaultMS(database.DefaultQueryTimeout)},
		{"config.network.timeout_ms", catalogDefaultMS(network.DefaultTimeout)},
		{"config.appium.session_timeout_ms", catalogDefaultMS(appium.DefaultSessionTimeout)},
		{"config.appium.element_timeout_ms", catalogDefaultMS(appium.DefaultElementTimeout)},
		{"config.jms.timeout_ms", catalogDefaultMS(jms.DefaultTimeout)},
		{"config.kafka.timeout_ms", catalogDefaultMS(kafka.DefaultTimeout)},
		{"config.kafka.partitions", kafka.DefaultMockPartitions},
		// Plain Kafka leaves the client maximum; only the eventhubs profile caps it.
		{"config.kafka.max_message_bytes", nil},
		{"config.eventhubs.timeout_ms", catalogDefaultMS(eventhubs.DefaultTimeout)},
		// Unset picks SAS when a connection string is present, else Azure AD.
		{"config.eventhubs.auth_type", nil},
	} {
		meta, ok := dsl.ConfigFieldForPath(tc.path)
		if !ok {
			t.Errorf("missing catalog entry %s", tc.path)
			continue
		}
		if meta.Default != tc.want {
			t.Errorf("%s: catalog Default %#v, adapter default %#v", tc.path, meta.Default, tc.want)
		}
	}
	if kafka.EventHubsProfileMaxMessageBytes != 1<<20 {
		t.Errorf("eventhubs profile record cap %d; update the config.kafka.max_message_bytes description", kafka.EventHubsProfileMaxMessageBytes)
	}
	meta, _ := dsl.ConfigFieldForPath("config.kafka.max_message_bytes")
	if !strings.Contains(meta.Description, fmt.Sprint(kafka.EventHubsProfileMaxMessageBytes)) {
		t.Errorf("config.kafka.max_message_bytes description %q must state the eventhubs profile cap", meta.Description)
	}
}

// Where 0 is the stored default and means "use the built-in value", the
// catalog Description must name that value so a catalog reader can see it.
func TestConfigCatalogZeroSentinelDescriptionsNameTheBuiltInValue(t *testing.T) {
	for _, tc := range []struct {
		path    string
		builtin string
	}{
		{"config.error_handling.retry_after_max_ms", fmt.Sprint(catalogDefaultMS(defaultRetryAfterCap))},
		{"config.results.message_detail.max_items", fmt.Sprint(defaultMessageDetailMaxItems)},
		{"config.results.message_detail.max_item_bytes", fmt.Sprint(defaultMessageDetailMaxItemBytes)},
		{"config.results.message_detail.max_total_bytes", fmt.Sprint(defaultMessageDetailMaxTotalBytes)},
		{"config.log.error_buffer_bytes", fmt.Sprint(defaultErrorBufferBytes)},
		{"config.pacing.quota.headroom_ratio", "1.0"},
	} {
		meta, ok := dsl.ConfigFieldForPath(tc.path)
		if !ok {
			t.Errorf("missing catalog entry %s", tc.path)
			continue
		}
		if !strings.Contains(meta.Description, "0 ") || !strings.Contains(meta.Description, tc.builtin) {
			t.Errorf("%s: description %q must say 0 uses the built-in %s", tc.path, meta.Description, tc.builtin)
		}
	}
	if got := normalizedMessageDetailMaxItems(0); got != defaultMessageDetailMaxItems {
		t.Errorf("message_detail.max_items 0 -> %d", got)
	}
}

// log.level and run_logic.auto_transactions accept any string in the
// validator, so the catalog must offer exactly the values the runtime acts on.
func TestConfigCatalogUnvalidatedSelectsMatchRuntimeSets(t *testing.T) {
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"config.log.level", []string{logLevelDisabled, logLevelStandard, logLevelExtended}},
		{"config.run_logic.auto_transactions", []string{autoTransactionsNone, autoTransactionsPerAction, autoTransactionsPerIteration}},
	} {
		meta, ok := dsl.ConfigFieldForPath(tc.path)
		if !ok {
			t.Errorf("missing catalog entry %s", tc.path)
			continue
		}
		if fmt.Sprint(meta.Options) != fmt.Sprint(tc.want) {
			t.Errorf("%s: catalog options %v, runtime acts on %v", tc.path, meta.Options, tc.want)
		}
	}
}
