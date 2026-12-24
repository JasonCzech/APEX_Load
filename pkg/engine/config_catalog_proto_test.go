package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gorillawebsocket "github.com/gorilla/websocket"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/protocol"
	wsproto "github.com/jasonczech/apexload/pkg/protocol/websocket"
)

// catalogProtoSweepSections are the native protocol sections whose settings
// reach an adapter only through buildProtoConfig.
var catalogProtoSweepSections = []string{"websocket", "grpc", "soap", "java_http", "database", "network", "appium", "jms", "kafka", "eventhubs"}

// catalogProtoSweepConsumedElsewhere lists scenario-scope catalog fields of
// those sections that an adapter does not read from the proto config map, with
// where they are read instead. Every path must still be in the catalog.
var catalogProtoSweepConsumedElsewhere = map[string]string{}

// The sweep sets a value other than the catalog Default, which is the
// adapter's missing-key behaviour (TestConfigCatalogNativeProtocolDefaultsMatchAdapters).
func catalogProtoSweepValue(entry dsl.ConfigFieldMeta) (any, bool) {
	switch entry.Type {
	case dsl.ConfigFieldTypeBoolean:
		return entry.Default != true, true
	case dsl.ConfigFieldTypeInt:
		if n, ok := entry.Default.(int); ok {
			return n + 7, true
		}
		return 7, true
	case dsl.ConfigFieldTypeFloat:
		return 1.5, true
	case dsl.ConfigFieldTypeSelect:
		for _, option := range entry.Options {
			if option != "" && option != fmt.Sprint(entry.Default) {
				return option, true
			}
		}
		return nil, false
	case dsl.ConfigFieldTypeString:
		return "sweep-value", true
	case dsl.ConfigFieldTypeStringList:
		return []string{"sweep-value"}, true
	case dsl.ConfigFieldTypeKeyValueMap:
		return map[string]string{"sweep_key": "sweep-value"}, true
	}
	return nil, false
}

func catalogProtoSweepScript(t *testing.T, protocol, path string, value any) *dsl.Script {
	t.Helper()
	root := map[string]any{"protocol": protocol}
	node := root
	segments := strings.Split(path, ".")
	for _, segment := range segments[:len(segments)-1] {
		child := map[string]any{}
		node[segment] = child
		node = child
	}
	node[segments[len(segments)-1]] = value
	raw, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("%s: marshal: %v", path, err)
	}
	var script dsl.Script
	if err := json.Unmarshal(raw, &script); err != nil {
		t.Fatalf("%s=%v does not decode into a script: %v", path, value, err)
	}
	return &script
}

// A scenario-scope setting a tester can change must change what the adapter
// receives, in both directions for a boolean: an explicit value that differs
// from the catalog default (which documents what the adapter does with a
// missing key) must reach the proto config instead of being dropped.
func TestCatalogScenarioScopeFieldsReachProtoConfig(t *testing.T) {
	// The case that motivated the sweep: turning reconnect off must reach the
	// WebSocket adapter, whose missing-key default is on.
	off := buildProtoConfig(catalogProtoSweepScript(t, "websocket", "config.websocket.reconnect", false))
	if v, ok := off["websocket_reconnect"]; !ok || v != false {
		t.Fatalf("websocket.reconnect=false: websocket_reconnect = %v (present %v), want explicit false", v, ok)
	}

	catalogPaths := map[string]bool{}
	checked := 0
	for _, entry := range dsl.ConfigCatalog() {
		catalogPaths[entry.Path] = true
		if !slices.Contains(entry.Scopes, dsl.ConfigScopeScenario) || entry.Secret {
			continue
		}
		section := strings.SplitN(strings.TrimPrefix(entry.Path, "config."), ".", 2)[0]
		if !slices.Contains(catalogProtoSweepSections, section) {
			continue
		}
		if _, ok := catalogProtoSweepConsumedElsewhere[entry.Path]; ok {
			continue
		}
		value, ok := catalogProtoSweepValue(entry)
		if !ok {
			continue
		}
		protocol := entry.Protocols[0]
		baseline := buildProtoConfig(catalogProtoSweepScript(t, protocol, "config."+section, map[string]any{}))
		changed := buildProtoConfig(catalogProtoSweepScript(t, protocol, entry.Path, value))
		if reflect.DeepEqual(baseline, changed) {
			t.Errorf("%s=%v does not reach the %s proto config", entry.Path, value, protocol)
		}
		if entry.Type == dsl.ConfigFieldTypeBoolean {
			other := buildProtoConfig(catalogProtoSweepScript(t, protocol, entry.Path, !value.(bool)))
			if reflect.DeepEqual(other, changed) {
				t.Errorf("%s: true and false build the same %s proto config", entry.Path, protocol)
			}
		}
		checked++
	}
	if checked < 40 {
		t.Fatalf("swept only %d catalog fields", checked)
	}
	for path := range catalogProtoSweepConsumedElsewhere {
		if !catalogPaths[path] {
			t.Errorf("%s is allow-listed but no longer in the catalog", path)
		}
	}
}

// websocketDialsAfterDrop runs the real WebSocket adapter with the proto config
// built from reconnect against a server that drops the first connection, and
// returns how many times the client dialled and the first failed send.
func websocketDialsAfterDrop(t *testing.T, reconnect *bool) (int32, error) {
	t.Helper()
	script := &dsl.Script{Protocol: "websocket", Config: dsl.ScriptConfig{BaseURL: "ws://example.test", WebSocket: dsl.WebSocketConfig{Reconnect: reconnect, WriteTimeoutMs: 2000}}}
	cfg := buildProtoConfig(script)
	var dials atomic.Int32
	upgrader := gorillawebsocket.Upgrader{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		if dials.Add(1) == 1 {
			_ = conn.UnderlyingConn().Close()
			return
		}
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	client := &wsproto.WebSocket{}
	if err := client.Init(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Teardown(context.Background()) }()
	if _, err := client.Execute(context.Background(), &protocol.Action{Type: "ws_connect", Target: "ws" + strings.TrimPrefix(server.URL, "http")}); err != nil {
		t.Fatal(err)
	}
	var lastErr error
	for i := 0; i < 50 && dials.Load() < 2 && lastErr == nil; i++ {
		result, err := client.Execute(context.Background(), &protocol.Action{Type: "ws_send", Body: []byte("hello")})
		switch {
		case err != nil:
			lastErr = err
		case result == nil || !result.Success:
			lastErr = fmt.Errorf("send failed: %+v", result)
		}
		if lastErr == nil {
			time.Sleep(10 * time.Millisecond)
		}
	}
	return dials.Load(), lastErr
}

func TestWebSocketReconnectSettingReachesAdapter(t *testing.T) {
	off := buildProtoConfig(&dsl.Script{Protocol: "websocket", Config: dsl.ScriptConfig{WebSocket: dsl.WebSocketConfig{Reconnect: dsl.BoolPtr(false)}}})
	if v, ok := off["websocket_reconnect"]; !ok || v != false {
		t.Fatalf("reconnect=false: websocket_reconnect = %v (present %v), want false", v, ok)
	}
	unset := buildProtoConfig(&dsl.Script{Protocol: "websocket"})
	if v, ok := unset["websocket_reconnect"]; ok {
		t.Fatalf("unset reconnect: websocket_reconnect = %v, want the key absent", v)
	}

	if dials, err := websocketDialsAfterDrop(t, dsl.BoolPtr(false)); dials != 1 || err == nil {
		t.Errorf("reconnect off: dials=%d err=%v, want one dial and the send error", dials, err)
	}
	// An unset value keeps the adapter default, which the catalog must state.
	dials, err := websocketDialsAfterDrop(t, nil)
	if dials != 2 || err != nil {
		t.Errorf("reconnect unset: dials=%d err=%v, want a reconnect and no error", dials, err)
	}
	for _, entry := range dsl.ConfigCatalog() {
		if entry.Path == "config.websocket.reconnect" && entry.Default != true {
			t.Errorf("catalog default for config.websocket.reconnect = %v, the adapter reconnects when unset", entry.Default)
		}
	}
}

// The app block reaches the protocol whole; a file the controller has not
// replaced by its uploaded reference is passed by name only, for the
// protocol to refuse.
func TestAppiumAppReachesProtoConfig(t *testing.T) {
	script := &dsl.Script{Protocol: "appium"}
	if app, set := ProtocolConfig(script, nil)["appium_app"]; set {
		t.Fatalf("a script without an app sends %v", app)
	}
	script.Config.Appium.App = dsl.AppiumAppConfig{Ref: "bs://c700", ID: "com.example.shop", Version: "4.2.0", Build: "120"}
	want := map[string]any{"ref": "bs://c700", "id": "com.example.shop", "version": "4.2.0", "build": "120"}
	if got := ProtocolConfig(script, nil)["appium_app"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("app = %v, want %v", got, want)
	}
	script.Config.Appium.App = dsl.AppiumAppConfig{File: dsl.AppiumAppFile{FileName: "shop.apk", StorageRef: "file:///assets/shop.apk"}}
	if got := ProtocolConfig(script, nil)["appium_app"]; !reflect.DeepEqual(got, map[string]any{"file": "shop.apk"}) {
		t.Fatalf("app = %v", got)
	}
}
