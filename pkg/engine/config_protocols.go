package engine

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/dslwalk"
	"github.com/jasonczech/apexload/pkg/protocol"
	httpprotocol "github.com/jasonczech/apexload/pkg/protocol/http"
)

// Per-protocol config appenders extracted from buildProtoConfigWithSecretResolver.
// Each reads one protocol section off the script and writes the flattened keys into
// cfg; secret resolution happens once in the orchestrator.

func appendHTTPConfig(cfg map[string]any, script *dsl.Script) {
	httpCfg := script.Config.HTTP
	cfg["receive_buffer_bytes"] = httpCfg.ReceiveBufferBytes
	cfg["max_meta_refresh"] = httpCfg.MaxMetaRefresh
	cfg["content_check_error_limit"] = httpCfg.ContentCheckErrorLimit
	cfg["challenge_delay_ms"] = httpCfg.AuthDelayMs
	for key, value := range map[string]*bool{"http_errors_as_warnings": httpCfg.HTTPErrorsAsWarnings, "fail_noncritical_resources": httpCfg.FailNonCriticalResources, "resource_timeout_as_warning": httpCfg.ResourceTimeoutAsWarning, "legacy_html_checks": httpCfg.LegacyHTMLChecks, "dns_cache": httpCfg.DNSCache} {
		if value != nil {
			cfg[key] = *value
		}
	}
	cfg["page_timeout_ms"] = float64(httpCfg.PageTimeoutMs)
	cfg["ip_version"] = httpCfg.IPVersion
	cfg["cache_max_unused_iterations"] = float64(httpCfg.CacheMaxUnusedIterations)
	cfg["cache_excluded_mime_types"] = httpCfg.CacheExcludedMIMETypes
	cfg["html_parse_mode"] = httpCfg.HTMLParseMode
	if scriptUsesHTMLSteps(script) {
		cfg[httpprotocol.HTMLPageContextConfig] = true
	}
	if httpCfg.AuraRecordedFailures != "" {
		cfg["aura_recorded_failures"] = httpCfg.AuraRecordedFailures
	}
	cfg["html_excluded_mime_types"] = httpCfg.HTMLExcludedMIMETypes
	// Timeouts
	if httpCfg.ConnectTimeoutMs > 0 {
		cfg["connect_timeout_ms"] = float64(httpCfg.ConnectTimeoutMs)
	}
	if httpCfg.RequestTimeoutMs > 0 {
		cfg["request_timeout_ms"] = float64(httpCfg.RequestTimeoutMs)
	}
	if httpCfg.TLSTimeoutMs > 0 {
		cfg["tls_timeout_ms"] = float64(httpCfg.TLSTimeoutMs)
	}
	if httpCfg.IdleTimeoutMs > 0 {
		cfg["idle_timeout_ms"] = float64(httpCfg.IdleTimeoutMs)
	}

	// Connection
	if httpCfg.MaxConnsPerHost > 0 {
		cfg["max_conns_per_host"] = float64(httpCfg.MaxConnsPerHost)
	}
	if httpCfg.MaxIdleConns > 0 {
		cfg["max_idle_conns"] = float64(httpCfg.MaxIdleConns)
	}
	if httpCfg.KeepAlive != nil {
		cfg["keep_alive"] = *httpCfg.KeepAlive
	}
	if httpCfg.Version != "" {
		cfg["http_version"] = httpCfg.Version
	} else if version := dsl.InheritedHTTPVersion(script); version != "" {
		cfg["http_version"] = version
	}
	if quic := httpCfg.QUIC; quic != nil {
		for key, value := range httpprotocol.QUICSettingsConfig(quic.HandshakeTimeoutMs, quic.MaxIdleTimeoutMs, quic.KeepAliveMs, quic.AltSvcCache, quic.BrokenTTLMs) {
			cfg[key] = value
		}
	}
	if httpCfg.MaxRedirects != nil {
		cfg["max_redirects"] = float64(*httpCfg.MaxRedirects)
	}
	if httpCfg.CookiesEnabled != nil {
		cfg["cookies_enabled"] = *httpCfg.CookiesEnabled
	}
	if httpCfg.CacheEnabled != nil {
		cfg["http_cache_enabled"] = *httpCfg.CacheEnabled
	}
	if httpCfg.Traceparent != nil {
		cfg["traceparent_enabled"] = *httpCfg.Traceparent
	}
	if httpCfg.TraceparentSampled != nil {
		cfg["traceparent_sampled"] = *httpCfg.TraceparentSampled
	}

	// Browser emulation headers
	if httpCfg.UserAgent != "" {
		cfg["user_agent"] = httpCfg.UserAgent
	}
	if httpCfg.AcceptEncoding != "" {
		cfg["accept_encoding"] = httpCfg.AcceptEncoding
	}
	if httpCfg.AcceptLanguage != "" {
		cfg["accept_language"] = httpCfg.AcceptLanguage
	}
	if len(httpCfg.DefaultHeaders) > 0 {
		cfg["default_headers"] = httpCfg.DefaultHeaders
	}
	if len(httpCfg.DefaultHeaderList) > 0 {
		headers := make(protocol.HeaderList, 0, len(httpCfg.DefaultHeaderList))
		for _, header := range httpCfg.DefaultHeaderList {
			headers = append(headers, protocol.HeaderEntry{Name: header.Name, Value: header.Value, Enabled: header.Enabled})
		}
		cfg["default_header_list"] = headers
	}
	appendBrowserEmulationHTTPConfig(cfg, script)
	if len(script.Config.WebRuntime.ContentChecks) > 0 {
		cfg["web_content_checks"] = flattenContentChecks(script.Config.WebRuntime.ContentChecks)
	}
	if filters := script.Config.WebRuntime.DownloadFilters; filters.Mode != "" {
		cfg["web_download_filters_mode"] = filters.Mode
		if len(filters.Hosts) > 0 {
			cfg["web_download_filters_hosts"] = filters.Hosts
		}
	}
	if dataFormatting := script.Config.WebRuntime.DataFormatting; dataFormatting.AutoDetect || len(dataFormatting.Chain) > 0 {
		if dataFormatting.AutoDetect {
			cfg["web_data_formatting_auto_detect"] = true
		}
		if len(dataFormatting.Chain) > 0 {
			cfg["web_data_formatting_chain"] = flattenDFEChain(dataFormatting.Chain)
		}
	}
	if networkCfg := script.Config.WebRuntime.NetworkSimulation; dsl.EffectiveNetworkSimulationMode(networkCfg) != "" {
		cfg["web_network_simulation_mode"] = dsl.EffectiveNetworkSimulationMode(networkCfg)
		if networkCfg.Preset != "" {
			cfg["web_network_simulation_preset"] = networkCfg.Preset
		}
		if networkCfg.BandwidthKbps > 0 {
			cfg["web_network_simulation_bandwidth_kbps"] = float64(networkCfg.BandwidthKbps)
		}
		if networkCfg.LatencyMs > 0 {
			cfg["web_network_simulation_latency_ms"] = float64(networkCfg.LatencyMs)
		}
		if networkCfg.JitterMs > 0 {
			cfg["web_network_simulation_jitter_ms"] = float64(networkCfg.JitterMs)
		}
		if networkCfg.PacketLossPct > 0 {
			cfg["web_network_simulation_packet_loss_pct"] = networkCfg.PacketLossPct
		}
	}
	if pool := normalizeSourceIPs(script.Config.WebRuntime.SourceIPs); len(pool) > 0 {
		cfg["web_source_ips"] = pool
	}
	if profiles := normalizeNetworkProfiles(script.Config.WebRuntime.NetworkProfiles); len(profiles) > 0 {
		cfg["web_network_profiles"] = profiles
	}
	if streamingCfg := script.Config.WebRuntime.Streaming; streamingCfg.Mode != "" || streamingCfg.BufferSizeSeconds > 0 || streamingCfg.FixedBitrateKbps > 0 || streamingCfg.BandwidthEstimation != "" {
		if streamingCfg.Mode != "" {
			cfg["web_streaming_mode"] = streamingCfg.Mode
		}
		if streamingCfg.BufferSizeSeconds > 0 {
			cfg["web_streaming_buffer_size_seconds"] = float64(streamingCfg.BufferSizeSeconds)
		}
		if streamingCfg.FixedBitrateKbps > 0 {
			cfg["web_streaming_fixed_bitrate_kbps"] = float64(streamingCfg.FixedBitrateKbps)
		}
		if streamingCfg.BandwidthEstimation != "" {
			cfg["web_streaming_bandwidth_estimation"] = streamingCfg.BandwidthEstimation
		}
	}
}

// appendBrowserEmulationHTTPConfig flattens config.browser_emulation into the
// HTTP protocol config. When a mode is selected it is authoritative for
// User-Agent / Accept-Language, overwriting the http.user_agent /
// http.accept_language emissions above; a set SimulateCache flag likewise
// overrides http_cache_enabled. A nil section leaves everything untouched.
func appendBrowserEmulationHTTPConfig(cfg map[string]any, script *dsl.Script) {
	emu := script.Config.BrowserEmulation
	if emu == nil {
		return
	}
	switch strings.ToLower(strings.TrimSpace(emu.Mode)) {
	case "custom":
		if ua := strings.TrimSpace(emu.CustomUserAgent); ua != "" {
			cfg["user_agent"] = ua
		}
	case "specific":
		if ua, _, ok := dsl.ResolveBrowserEmulationUserAgent(emu.BrowserType, emu.BrowserVersion, emu.Platform); ok {
			cfg["user_agent"] = ua
		}
	}
	if lang := dsl.AcceptLanguageForLanguage(emu.Language); lang != "" {
		cfg["accept_language"] = lang
	}

	cache := emu.Cache
	if cache == nil {
		return
	}
	if cache.SimulateCache != nil {
		cfg["http_cache_enabled"] = *cache.SimulateCache
	}
	if cache.CacheContentURLs != nil {
		cfg["http_cache_content_urls_only"] = *cache.CacheContentURLs
	}
	if cache.CheckNewerVersions != nil {
		cfg["http_cache_check_newer_versions"] = *cache.CheckNewerVersions
	}
	if cache.NewUserEachIteration != nil {
		// Emitted for flattened-config visibility/parity only: the per-iteration
		// cache+cookie clear is driven directly off the DSL by the engine's
		// browserEmulationNewUserEachIteration, not by this key.
		cfg["http_cache_clear_per_iteration"] = *cache.NewUserEachIteration
	}
	if cache.DownloadNonHTML != nil {
		cfg["http_download_non_html_resources"] = *cache.DownloadNonHTML
	}
	if cache.SimulatePrefetch != nil {
		cfg["http_simulate_prefetch"] = *cache.SimulatePrefetch
	}
}

func appendWebSocketConfig(cfg map[string]any, script *dsl.Script) {
	webSocketCfg := script.Config.WebSocket
	if webSocketCfg.CallbackIntervalMs > 0 {
		cfg["websocket_callback_interval_ms"] = webSocketCfg.CallbackIntervalMs
	}
	if webSocketCfg.ReadTimeoutMs > 0 {
		cfg["websocket_read_timeout_ms"] = float64(webSocketCfg.ReadTimeoutMs)
	}
	if webSocketCfg.WriteTimeoutMs > 0 {
		cfg["websocket_write_timeout_ms"] = float64(webSocketCfg.WriteTimeoutMs)
	}
	if webSocketCfg.MaxMessageSize > 0 {
		cfg["websocket_max_message_size"] = float64(webSocketCfg.MaxMessageSize)
	}
	if webSocketCfg.Subprotocol != "" {
		cfg["websocket_subprotocol"] = webSocketCfg.Subprotocol
	}
	if webSocketCfg.Origin != "" {
		cfg["websocket_origin"] = webSocketCfg.Origin
	}
	if webSocketCfg.Compression {
		cfg["websocket_compression"] = true
	}
	// The adapter reconnects when the key is absent, so an explicit false
	// must be sent for "off" to take effect.
	if webSocketCfg.Reconnect != nil {
		cfg["websocket_reconnect"] = *webSocketCfg.Reconnect
	}
}

func appendGRPCConfig(cfg map[string]any, script *dsl.Script) {
	grpcCfg := script.Config.GRPC
	if len(grpcCfg.ProtoFiles) > 0 {
		cfg["grpc_proto_files"] = grpcCfg.ProtoFiles
	}
	if grpcCfg.UseReflection {
		cfg["grpc_use_reflection"] = true
	}
	if grpcCfg.PlainText {
		cfg["grpc_plain_text"] = true
	}
	if grpcCfg.MaxRecvMsgSize > 0 {
		cfg["grpc_max_recv_msg_size"] = float64(grpcCfg.MaxRecvMsgSize)
	}
	if grpcCfg.TimeoutMs > 0 {
		cfg["grpc_timeout_ms"] = float64(grpcCfg.TimeoutMs)
	}
	if len(grpcCfg.Metadata) > 0 {
		cfg["grpc_metadata"] = grpcCfg.Metadata
	}
	if grpcCfg.Authority != "" {
		cfg["grpc_authority"] = grpcCfg.Authority
	}
}

func appendJavaHTTPConfig(cfg map[string]any, script *dsl.Script) {
	javaHTTPCfg := script.Config.JavaHTTP
	if javaHTTPCfg.Codec != "" {
		cfg["java_http_codec"] = javaHTTPCfg.Codec
	}
	if javaHTTPCfg.HelperMode != "" {
		cfg["java_http_helper_mode"] = javaHTTPCfg.HelperMode
	}
	if javaHTTPCfg.ContentType != "" {
		cfg["java_http_content_type"] = javaHTTPCfg.ContentType
	}
	if javaHTTPCfg.Accept != "" {
		cfg["java_http_accept"] = javaHTTPCfg.Accept
	}
	if javaHTTPCfg.BodyEncoding != "" {
		cfg["java_http_body_encoding"] = javaHTTPCfg.BodyEncoding
	}
	if javaHTTPCfg.ObjectSchema != "" {
		cfg["java_http_object_schema"] = javaHTTPCfg.ObjectSchema
	}
	if len(javaHTTPCfg.RequestMapping) > 0 {
		cfg["java_http_request_mapping"] = javaHTTPCfg.RequestMapping
	}
	if len(javaHTTPCfg.ResponseMapping) > 0 {
		cfg["java_http_response_mapping"] = javaHTTPCfg.ResponseMapping
	}
	if javaHTTPCfg.ExtractorType != "" {
		cfg["java_http_extractor_type"] = javaHTTPCfg.ExtractorType
	}
	if javaHTTPCfg.PreserveBinaryResult {
		cfg["java_http_preserve_binary_result"] = true
	}
}

func appendJavaVuserConfig(cfg map[string]any, script *dsl.Script) {
	javaVuserCfg := script.Config.JavaVuser
	// Java Vuser enablement and the runner command/harness/working-directory
	// are operator-owned: the protocol resolves them from process environment
	// (APEXLOAD_JAVA_VUSER_*), never from uploaded script DSL. Deliberately do
	// NOT flatten javaVuserCfg.Enabled/RunnerCommand/HarnessJar/WorkDir/
	// MaxProcesses here. Reviewed Java scripts may select a JDK home, add JVM
	// options, and script-controlled path references to operator-provisioned
	// precompiled artifacts,
	// but they cannot enable execution or replace the runner/harness.
	if javaVuserCfg.JDKSelection != "" {
		cfg["java_vuser_jdk_selection"] = javaVuserCfg.JDKSelection
	}
	if javaVuserCfg.JDKHome != "" {
		cfg["java_vuser_jdk_home"] = javaVuserCfg.JDKHome
	}
	if len(javaVuserCfg.AdditionalVMParameters) > 0 {
		cfg["java_vuser_additional_vm_parameters"] = javaVuserCfg.AdditionalVMParameters
	}
	if len(javaVuserCfg.Classpath) > 0 {
		cfg["java_vuser_classpath"] = javaVuserCfg.Classpath
	}
	// User-supplied classpath JAR bindings. Carried through so the protocol/
	// sidecar can materialize uploaded dependencies into the runner workDir
	// before resolving the classpath. Operator-owned; only entries the author
	// explicitly attached an asset to are affected. Flattened as the typed
	// slice; the protocol reader tolerates a JSON round-trip to []any(map).
	if len(javaVuserCfg.ClasspathAssets) > 0 {
		cfg["java_vuser_classpath_assets"] = javaVuserCfg.ClasspathAssets
	}
	if javaVuserCfg.UseXBootClasspath != nil {
		cfg["java_vuser_use_xbootclasspath"] = *javaVuserCfg.UseXBootClasspath
	}
	if javaVuserCfg.DedicatedClassLoader != nil {
		cfg["java_vuser_dedicated_class_loader"] = *javaVuserCfg.DedicatedClassLoader
	}
	// Flattened for runtime-settings report/evidence parity only. The skip is
	// enforced engine-side in resolveAction (the automatic lr_parameters
	// snapshot never runs); the protocol and sidecar ignore this key.
	if javaVuserCfg.SkipParameterEvaluation != nil {
		cfg["java_vuser_skip_parameter_evaluation"] = *javaVuserCfg.SkipParameterEvaluation
	}
	if javaVuserCfg.StartupTimeoutMs > 0 {
		cfg["java_vuser_startup_timeout_ms"] = float64(javaVuserCfg.StartupTimeoutMs)
	}
	if javaVuserCfg.ActionTimeoutMs > 0 {
		cfg["java_vuser_action_timeout_ms"] = float64(javaVuserCfg.ActionTimeoutMs)
	}
}

func appendSOAPConfig(cfg map[string]any, script *dsl.Script) {
	soapCfg := script.Config.SOAP
	if soapCfg.Version != "" {
		cfg["soap_version"] = soapCfg.Version
	}
	if len(soapCfg.Namespaces) > 0 {
		cfg["soap_namespaces"] = soapCfg.Namespaces
	}
	if ws := soapCfg.WSSecurity; ws != nil {
		if token := ws.UsernameToken; token != nil {
			if token.Username != "" {
				cfg["soap_ws_security_username"] = token.Username
			}
			if token.Password != "" {
				cfg["soap_ws_security_password"] = token.Password
				// Origin, not shape: only a secret-store reference marks the
				// password for withholding from SOAP snapshots and evidence.
				if containsPlatformSecretReference(token.Password) {
					cfg["soap_ws_security_password_secret_store"] = true
				}
			}
			if token.PasswordType != "" {
				cfg["soap_ws_security_password_type"] = token.PasswordType
			}
			if token.Nonce {
				cfg["soap_ws_security_nonce"] = true
			}
			if token.Created {
				cfg["soap_ws_security_created"] = true
			}
		}
		if timestamp := ws.Timestamp; timestamp != nil {
			cfg["soap_ws_security_timestamp_ttl_seconds"] = float64(timestamp.TTLSeconds)
		}
	}
	if soapCfg.FaultHandling.FailOnFault != nil && *soapCfg.FaultHandling.FailOnFault {
		cfg["soap_fault_fail_on_fault"] = true
	}
}

func appendDatabaseConfig(cfg map[string]any, script *dsl.Script) {
	databaseCfg := script.Config.Database
	if databaseCfg.Driver != "" {
		cfg["database_driver"] = databaseCfg.Driver
	}
	if databaseCfg.DSN != "" {
		cfg["database_dsn"] = databaseCfg.DSN
	}
	if databaseCfg.DSNSecret != "" {
		cfg["database_dsn_secret"] = databaseCfg.DSNSecret
	}
	if databaseCfg.MaxOpenConns > 0 {
		cfg["database_max_open_conns"] = float64(databaseCfg.MaxOpenConns)
	}
	if databaseCfg.MaxIdleConns > 0 {
		cfg["database_max_idle_conns"] = float64(databaseCfg.MaxIdleConns)
	}
	if databaseCfg.ConnMaxLifetimeMs > 0 {
		cfg["database_conn_max_lifetime_ms"] = float64(databaseCfg.ConnMaxLifetimeMs)
	}
	if databaseCfg.QueryTimeoutMs > 0 {
		cfg["database_query_timeout_ms"] = float64(databaseCfg.QueryTimeoutMs)
	}
	if databaseCfg.MaxRows > 0 {
		cfg["database_max_rows"] = float64(databaseCfg.MaxRows)
	}
	if databaseCfg.ReadOnly {
		cfg["database_read_only"] = true
	}
	if databaseCfg.RollbackOnTeardown {
		cfg["database_rollback_on_teardown"] = true
	}
}

func appendNetworkConfig(cfg map[string]any, script *dsl.Script) {
	networkCfg := script.Config.Network
	if networkCfg.Subprotocol != "" {
		cfg["network_subprotocol"] = networkCfg.Subprotocol
	}
	if networkCfg.Host != "" {
		cfg["network_host"] = networkCfg.Host
	}
	if networkCfg.Address != "" {
		cfg["network_address"] = networkCfg.Address
	}
	if networkCfg.Port > 0 {
		cfg["network_port"] = float64(networkCfg.Port)
	}
	if networkCfg.TimeoutMs > 0 {
		cfg["network_timeout_ms"] = float64(networkCfg.TimeoutMs)
	}
	if networkCfg.TLS {
		cfg["network_tls"] = true
	}
	if networkCfg.Username != "" {
		cfg["network_username"] = networkCfg.Username
	}
	if networkCfg.Password != "" {
		cfg["network_password"] = networkCfg.Password
	}
	if networkCfg.From != "" {
		cfg["network_from"] = networkCfg.From
	}
	if len(networkCfg.To) > 0 {
		cfg["network_to"] = networkCfg.To
	}
	if networkCfg.BaseDN != "" {
		cfg["network_base_dn"] = networkCfg.BaseDN
	}
}

func appendAppiumConfig(cfg map[string]any, script *dsl.Script) {
	appiumCfg := script.Config.Appium
	if appiumCfg.ServerURL != "" {
		cfg["appium_server_url"] = appiumCfg.ServerURL
	}
	if len(appiumCfg.Capabilities) > 0 {
		// Secret resolution copies it, {{secret.NAME}} values resolved.
		cfg["appium_capabilities"] = appiumCfg.Capabilities
	}
	if devices := dsl.AppiumDevices(script); len(devices) > 0 {
		// Resolved like the capabilities. Each virtual user's own config
		// holds its entry beside the list (withDeviceConfig).
		entries := make([]any, len(devices))
		for index, device := range devices {
			entries[index] = deviceprovider.DeviceSelector(device).Config()
		}
		cfg[deviceprovider.ConfigDevicesKey] = entries
	}
	if appiumCfg.SessionTimeoutMs > 0 {
		cfg["appium_session_timeout_ms"] = float64(appiumCfg.SessionTimeoutMs)
	}
	if appiumCfg.ElementTimeoutMs > 0 {
		cfg["appium_element_timeout_ms"] = float64(appiumCfg.ElementTimeoutMs)
	}
	if appiumCfg.Provider.Name != "" {
		cfg["appium_provider"] = appiumCfg.Provider.Name
	}
	if len(appiumCfg.Provider.Options) > 0 {
		// Resolved like the capabilities.
		cfg[deviceprovider.ConfigOptionsKey] = appiumCfg.Provider.Options
	}
	if app := appiumCfg.App; !app.IsZero() {
		fields := map[string]any{}
		for key, value := range map[string]string{"ref": app.Ref, "id": app.ID, "version": app.Version, "build": app.Build} {
			if value != "" {
				fields[key] = value
			}
		}
		if !app.File.IsZero() {
			// The controller replaces a file by its uploaded reference; the
			// protocol refuses one that is left.
			fields["file"] = app.File.FileName
		}
		cfg[deviceprovider.ConfigAppKey] = fields
	}
	timing := appiumCfg.Timing
	if timing.Settle != "" {
		cfg["appium_timing_settle"] = timing.Settle
	}
	if timing.StableMs > 0 {
		cfg["appium_timing_stable_ms"] = float64(timing.StableMs)
	}
	if timing.Probe != "" {
		cfg["appium_timing_probe"] = timing.Probe
	}
	if timing.HubCorrection != nil {
		cfg["appium_timing_hub_correction"] = *timing.HubCorrection
	}
	if dsl.AppiumScriptLaunchesApp(script) {
		// An app-only session (appium:app) finds the app it opened with
		// only for a script that launches it.
		cfg["appium_launch_steps"] = true
	}
	metrics := appiumCfg.Metrics
	if metrics.Enabled != nil {
		cfg["appium_metrics_enabled"] = *metrics.Enabled
	}
	if metrics.IntervalMs > 0 {
		cfg["appium_metrics_interval_ms"] = float64(metrics.IntervalMs)
	}
	evidence := appiumCfg.Evidence
	if evidence.RelaunchAfterCrash != nil {
		cfg["appium_evidence_relaunch_after_crash"] = *evidence.RelaunchAfterCrash
	}
	if evidence.Video != nil {
		cfg["appium_evidence_video"] = *evidence.Video
	}
	if evidence.VideoSegmentSeconds > 0 {
		cfg["appium_evidence_video_segment_seconds"] = float64(evidence.VideoSegmentSeconds)
	}
	if evidence.KeepPixelsAfterSecret != nil {
		cfg["appium_evidence_keep_pixels_after_sensitive_input"] = *evidence.KeepPixelsAfterSecret
	}
	if evidence.DeviceLog != nil {
		cfg["appium_evidence_device_log"] = *evidence.DeviceLog
	}
}

func appendBrowserConfig(cfg map[string]any, script *dsl.Script) {
	browserCfg := script.Config.Browser
	if browserCfg.CaptureDocumentMetrics != nil {
		cfg["browser_capture_document_metrics"] = *browserCfg.CaptureDocumentMetrics
	}
	if browserCfg.CaptureInteractions != nil {
		cfg["browser_capture_interactions"] = *browserCfg.CaptureInteractions
		cfg["browser_interaction_evidence_version"] = protocol.BrowserInteractionVersion4
	}
	policy := "persistent_context"
	if browserEmulationNewUserEachIteration(&script.Config) {
		policy = "cookies_each_iteration"
		if script.Config.BrowserEmulation.Cache.ClearCacheForNewUser == nil || *script.Config.BrowserEmulation.Cache.ClearCacheForNewUser {
			policy = "cookies_and_cache_each_iteration"
		}
	}
	if browserCfg.NewUserPerIter != nil && *browserCfg.NewUserPerIter {
		policy = "context_each_iteration"
	}
	cfg["browser_runtime_new_user_policy"] = policy
	if browserCfg.StorageState != "" {
		cfg["browser_storage_state"] = browserCfg.StorageState
	}
	if session := browserCfg.Session; session != nil && session.Strategy == dsl.BrowserSessionStorageStatePool {
		states := make([]string, len(session.Identities))
		for i, identity := range session.Identities {
			states[i] = identity.StorageState
		}
		cfg[browserSessionStorageStatesKey] = states
	}
	if session := browserCfg.Session; session != nil && session.Strategy == dsl.BrowserSessionSalesforceJWT && session.JWT != nil {
		// Each observer signs in as its own username (browser_identity_username).
		cfg["browser_session_jwt_login_url"] = session.JWT.LoginURL
		cfg["browser_session_jwt_client_id"] = session.JWT.ClientID
		cfg["browser_session_jwt_private_key"] = session.JWT.PrivateKey
		cfg["browser_session_jwt_audience"] = session.JWT.Audience
		cfg["browser_session_jwt_start_url"] = dsl.BrowserSessionJWTStartURL(session.JWT)
	}
	if browserCfg.EPTCalibration != nil && *browserCfg.EPTCalibration {
		cfg["browser_ept_calibration"] = true
	}
	cfg["browser_system_language"] = browserCfg.SystemLanguage
	cfg["browser_available_screen_width"] = browserCfg.AvailableScreenWidth
	cfg["browser_available_screen_height"] = browserCfg.AvailableScreenHeight
	if browserCfg.Engine != "" {
		cfg["browser_engine"] = browserCfg.Engine
	}
	if version := recordedBrowserVersion(script); version != "" {
		cfg["browser_recorded_version"] = version
	}
	if quic := strings.TrimSpace(browserCfg.QUIC); quic != "" {
		cfg["browser_quic"] = quic
	}
	if browserCfg.Headless != nil {
		cfg["browser_headless"] = *browserCfg.Headless
	}
	if browserCfg.CacheEnabled != nil {
		cfg["browser_cache_enabled"] = *browserCfg.CacheEnabled
	}
	if browserCfg.CacheContentURLs != nil {
		cfg["browser_cache_content_urls"] = *browserCfg.CacheContentURLs
	}
	if browserCfg.CheckNewerVersions != nil {
		cfg["browser_check_newer_versions"] = *browserCfg.CheckNewerVersions
	}
	if browserCfg.DownloadResources != "" {
		cfg["browser_download_resources"] = browserCfg.DownloadResources
	}
	if browserCfg.DownloadResources == "recorded" {
		if recordedResources, ok := recordedResourceURLs(script); ok {
			cfg["browser_recorded_resources_available"] = true
			cfg["browser_recorded_resources"] = recordedResources
		}
	}
	if browserCfg.SlowMoMs > 0 {
		cfg["browser_slow_mo_ms"] = float64(browserCfg.SlowMoMs)
	}
	if browserCfg.UserAgent != "" {
		cfg["browser_user_agent"] = browserCfg.UserAgent
	}
	if browserCfg.Locale != "" {
		cfg["browser_locale"] = browserCfg.Locale
	}
	if browserCfg.Timezone != "" {
		cfg["browser_timezone"] = browserCfg.Timezone
	}
	if browserCfg.Geolocation.Latitude != nil {
		cfg["browser_geolocation_latitude"] = *browserCfg.Geolocation.Latitude
	}
	if browserCfg.Geolocation.Longitude != nil {
		cfg["browser_geolocation_longitude"] = *browserCfg.Geolocation.Longitude
	}
	if browserCfg.Geolocation.Accuracy != nil {
		cfg["browser_geolocation_accuracy"] = *browserCfg.Geolocation.Accuracy
	}
	if browserCfg.HTTPCredentials.Username != "" {
		cfg["browser_http_credentials_username"] = browserCfg.HTTPCredentials.Username
	}
	if browserCfg.HTTPCredentials.Password != "" {
		cfg["browser_http_credentials_password"] = browserCfg.HTTPCredentials.Password
	}
	if browserCfg.HTTPCredentials.Origin != "" {
		cfg["browser_http_credentials_origin"] = browserCfg.HTTPCredentials.Origin
	}
	if browserCfg.HTTPCredentials.Send != "" {
		cfg["browser_http_credentials_send"] = browserCfg.HTTPCredentials.Send
	}
	if browserCfg.Proxy.Server != "" {
		cfg["browser_proxy_server"] = browserCfg.Proxy.Server
	}
	if browserCfg.Proxy.Bypass != "" {
		cfg["browser_proxy_bypass"] = browserCfg.Proxy.Bypass
	}
	// Without a proxy server the browser never uses proxy credentials, and
	// their secrets are not required (dsl.BrowserProxyCredentialsActive), so
	// they are not handed to the runtime to resolve.
	if dsl.BrowserProxyCredentialsActive(browserCfg.Proxy) {
		if browserCfg.Proxy.Username != "" {
			cfg["browser_proxy_username"] = browserCfg.Proxy.Username
		}
		if browserCfg.Proxy.Password != "" {
			cfg["browser_proxy_password"] = browserCfg.Proxy.Password
		}
	}
	if len(browserCfg.ClientCertificates) > 0 {
		certificates := make([]map[string]any, 0, len(browserCfg.ClientCertificates))
		for _, certificate := range browserCfg.ClientCertificates {
			item := map[string]any{}
			if certificate.Origin != "" {
				item["origin"] = certificate.Origin
			}
			if certificate.CertPath != "" {
				item["cert_path"] = certificate.CertPath
			}
			if certificate.KeyPath != "" {
				item["key_path"] = certificate.KeyPath
			}
			if certificate.PfxPath != "" {
				item["pfx_path"] = certificate.PfxPath
			}
			if certificate.Passphrase != "" {
				item["passphrase"] = certificate.Passphrase
			}
			certificates = append(certificates, item)
		}
		cfg["browser_client_certificates"] = certificates
	}
	if browserCfg.DeviceProfile != "" {
		cfg["browser_device_profile"] = browserCfg.DeviceProfile
	}
	if browserCfg.TouchMode != nil {
		cfg["browser_touch_mode"] = *browserCfg.TouchMode
	}
	if browserCfg.Orientation != "" {
		cfg["browser_orientation"] = browserCfg.Orientation
	}
	if browserCfg.ClientMetrics != nil {
		cfg["browser_client_metrics"] = *browserCfg.ClientMetrics
	}
	if browserCfg.ExperienceCanary {
		cfg["browser_experience_canary"] = true
	}
	if browserCfg.Traceparent != nil {
		cfg["browser_traceparent"] = *browserCfg.Traceparent
	}
	if browserCfg.HARCapture != "" {
		cfg["browser_har_capture"] = browserCfg.HARCapture
	}
	if browserCfg.HARCapturePolicy != "" {
		cfg["browser_har_capture_policy"] = browserCfg.HARCapturePolicy
	}
	if browserCfg.HARSLAThresholdMs > 0 {
		cfg["browser_har_sla_breach_ms"] = float64(browserCfg.HARSLAThresholdMs)
	}
	if browserCfg.HARArtifactDir != "" {
		cfg["browser_har_dir"] = browserCfg.HARArtifactDir
	}
	if browserCfg.CaptureScreenshots != "" {
		cfg["browser_capture_screenshots"] = browserCfg.CaptureScreenshots
	}
	if browserCfg.Viewport.Width > 0 {
		cfg["browser_viewport_width"] = float64(browserCfg.Viewport.Width)
	}
	if browserCfg.Viewport.Height > 0 {
		cfg["browser_viewport_height"] = float64(browserCfg.Viewport.Height)
	}
}

func appendJMSConfig(cfg map[string]any, script *dsl.Script) {
	jmsCfg := script.Config.JMS
	if jmsCfg.Provider != "" {
		cfg["jms_provider"] = jmsCfg.Provider
	}
	if jmsCfg.BrokerURL != "" {
		cfg["broker_url"] = jmsCfg.BrokerURL
	}
	if jmsCfg.MessageVPN != "" {
		cfg["jms_message_vpn"] = jmsCfg.MessageVPN
	}
	if jmsCfg.Username != "" {
		cfg["jms_username"] = jmsCfg.Username
	}
	if jmsCfg.Password != "" {
		cfg["jms_password"] = jmsCfg.Password
	}
	if jmsCfg.ClientID != "" {
		cfg["jms_client_id"] = jmsCfg.ClientID
	}
	if jmsCfg.Destination != "" {
		cfg["jms_destination"] = jmsCfg.Destination
	}
	if jmsCfg.DestinationType != "" {
		cfg["jms_destination_type"] = jmsCfg.DestinationType
	}
	if jmsCfg.Subscription != "" {
		cfg["jms_subscription"] = jmsCfg.Subscription
	}
	if jmsCfg.ReplyTo != "" {
		cfg["jms_reply_to"] = jmsCfg.ReplyTo
	}
	if jmsCfg.Acknowledgement != "" {
		cfg["jms_acknowledgement"] = jmsCfg.Acknowledgement
	}
	if jmsCfg.DeliveryMode != "" {
		cfg["jms_delivery_mode"] = jmsCfg.DeliveryMode
	}
	if jmsCfg.TimeoutMs > 0 {
		cfg["jms_timeout_ms"] = float64(jmsCfg.TimeoutMs)
	}
	if len(jmsCfg.Properties) > 0 {
		cfg["jms_properties"] = jmsCfg.Properties
	}
	if jmsCfg.TLS != nil {
		if jmsCfg.TLS.CACertSecret != "" {
			cfg["jms_tls_ca_cert_secret"] = jmsCfg.TLS.CACertSecret
		}
		if jmsCfg.TLS.TrustStoreRef != "" {
			cfg["jms_tls_trust_store_ref"] = jmsCfg.TLS.TrustStoreRef
		}
		if jmsCfg.TLS.InsecureSkipVerify {
			cfg["jms_tls_insecure_skip_verify"] = true
		}
	}
	if jmsCfg.Mock {
		cfg["jms_mock"] = true
	}
}

func appendKafkaConfig(cfg map[string]any, script *dsl.Script) {
	kafkaCfg := script.Config.Kafka
	if p := kafkaCfg.Producer; p != nil {
		for key, value := range map[string]*int{"retries": p.Retries, "linger_ms": p.LingerMs, "batch_bytes": p.BatchBytes, "buffer_bytes": p.BufferBytes, "admission_timeout_ms": p.AdmissionTimeoutMs, "delivery_timeout_ms": p.DeliveryTimeoutMs, "request_timeout_ms": p.RequestTimeoutMs, "max_in_flight_requests": p.MaxInFlightRequests} {
			if value != nil {
				cfg["kafka_producer_"+key] = float64(*value)
			}
		}
	}
	if kafkaCfg.TLS != nil {
		cfg["kafka_tls_min_version"] = kafkaCfg.TLS.MinVersion
		cfg["kafka_tls_max_version"] = kafkaCfg.TLS.MaxVersion
	}
	if o := kafkaCfg.OAuth; o != nil {
		cfg["kafka_oauth_mode"] = o.Mode
		cfg["kafka_oauth_token_url"] = o.TokenURL
		cfg["kafka_oauth_client_id"] = o.ClientID
		cfg["kafka_oauth_client_secret"] = o.ClientSecretRef
		if strings.TrimSpace(o.ClientSecretRef) == "" && o.ClientSecret != "" {
			cfg["kafka_oauth_client_secret_literal"] = o.ClientSecret
		}
		cfg["kafka_oauth_client_scope"] = o.Scope
		cfg["kafka_oauth_authentication_method"] = o.AuthenticationMethod
	}
	if len(kafkaCfg.Brokers) > 0 {
		cfg["kafka_brokers"] = kafkaCfg.Brokers
	}
	if kafkaCfg.Profile != "" {
		cfg["kafka_profile"] = kafkaCfg.Profile
	}
	if kafkaCfg.MaxMessageBytes > 0 {
		cfg["kafka_max_message_bytes"] = float64(kafkaCfg.MaxMessageBytes)
	}
	if kafkaCfg.Serialization != "" {
		cfg["kafka_serialization"] = kafkaCfg.Serialization
	}
	if kafkaCfg.SchemaRegistryURL != "" {
		cfg["kafka_schema_registry_url"] = kafkaCfg.SchemaRegistryURL
	}
	if kafkaCfg.Subject != "" {
		cfg["kafka_subject"] = kafkaCfg.Subject
	}
	if kafkaCfg.Schema != "" {
		cfg["kafka_schema"] = kafkaCfg.Schema
	}
	if kafkaCfg.SchemaID > 0 {
		cfg["kafka_schema_id"] = float64(kafkaCfg.SchemaID)
	}
	if kafkaCfg.SecurityProtocol != "" {
		cfg["kafka_security_protocol"] = kafkaCfg.SecurityProtocol
	}
	if kafkaCfg.SASLMechanism != "" {
		cfg["kafka_sasl_mechanism"] = kafkaCfg.SASLMechanism
	}
	if kafkaCfg.SASLUsername != "" {
		cfg["kafka_sasl_username"] = kafkaCfg.SASLUsername
	}
	if kafkaCfg.SASLPassword != "" {
		cfg["kafka_sasl_password"] = kafkaCfg.SASLPassword
	}
	if kafkaCfg.SASLPasswordSecret != "" {
		cfg["kafka_sasl_password_secret"] = kafkaCfg.SASLPasswordSecret
	}
	if kafkaCfg.OAuthScope != "" {
		cfg["kafka_oauth_scope"] = kafkaCfg.OAuthScope
	}
	if kafkaCfg.TLS != nil {
		if kafkaCfg.TLS.InsecureSkipVerify {
			cfg["kafka_tls_insecure_skip_verify"] = true
		}
		if kafkaCfg.TLS.ClientCertFile != "" {
			cfg["kafka_tls_client_cert_file"] = kafkaCfg.TLS.ClientCertFile
		}
		if kafkaCfg.TLS.ClientKeyFile != "" {
			cfg["kafka_tls_client_key_file"] = kafkaCfg.TLS.ClientKeyFile
		}
		if kafkaCfg.TLS.CACertFile != "" {
			cfg["kafka_tls_ca_cert_file"] = kafkaCfg.TLS.CACertFile
		}
	}
	if kafkaCfg.ClientID != "" {
		cfg["kafka_client_id"] = kafkaCfg.ClientID
	}
	if kafkaCfg.ConsumerGroup != "" {
		cfg["kafka_consumer_group"] = kafkaCfg.ConsumerGroup
	}
	if kafkaCfg.Topic != "" {
		cfg["kafka_topic"] = kafkaCfg.Topic
	}
	if kafkaCfg.Acks != "" {
		cfg["kafka_acks"] = kafkaCfg.Acks
	}
	if kafkaCfg.Idempotence != "" {
		cfg["kafka_idempotence"] = kafkaCfg.Idempotence
	}
	if kafkaCfg.ConsumerTransactions {
		cfg["kafka_consumer_transactions"] = true
	}
	if kafkaCfg.TransactionalID != "" {
		cfg["kafka_transactional_id"] = kafkaCfg.TransactionalID
	}
	if kafkaCfg.IsolationLevel != "" {
		cfg["kafka_isolation_level"] = kafkaCfg.IsolationLevel
	}
	if kafkaCfg.Compression != "" {
		cfg["kafka_compression"] = kafkaCfg.Compression
	}
	if kafkaCfg.PartitionStrategy != "" {
		cfg["kafka_partition_strategy"] = kafkaCfg.PartitionStrategy
	}
	if kafkaCfg.AutoOffsetReset != "" {
		cfg["kafka_auto_offset_reset"] = kafkaCfg.AutoOffsetReset
	}
	if kafkaCfg.Partitions > 0 {
		cfg["kafka_partitions"] = float64(kafkaCfg.Partitions)
	}
	if kafkaCfg.TimeoutMs > 0 {
		cfg["kafka_timeout_ms"] = float64(kafkaCfg.TimeoutMs)
	}
	if len(kafkaCfg.Properties) > 0 {
		cfg["kafka_properties"] = kafkaCfg.Properties
	}
	if kafkaCfg.Mock {
		cfg["kafka_mock"] = true
	}
}

func appendEventHubsConfig(cfg map[string]any, script *dsl.Script) {
	ehCfg := script.Config.EventHubs
	if ehCfg.ObservePartitionTail {
		cfg["eventhubs_observe_partition_tail"] = true
	}
	if ehCfg.TailPollIntervalMs > 0 {
		cfg["eventhubs_tail_poll_interval_ms"] = ehCfg.TailPollIntervalMs
	}
	if ehCfg.ProcessorMaxPartitions > 0 {
		cfg["eventhubs_processor_max_partitions"] = ehCfg.ProcessorMaxPartitions
	}
	if ehCfg.OwnerLevel != nil {
		cfg["eventhubs_owner_level"] = *ehCfg.OwnerLevel
	}
	if ehCfg.ConsumerMode != "" {
		cfg["eventhubs_consumer_mode"] = ehCfg.ConsumerMode
	}
	if ehCfg.CheckpointContainerURL != "" {
		cfg["eventhubs_checkpoint_container_url"] = ehCfg.CheckpointContainerURL
	}
	if c := script.Config.JMeter; c != nil {
		cfg["eventhubs_producer_lifecycle"] = c.ProducerLifecycle
		cfg["eventhubs_sample_timing"] = c.SampleTiming
	}
	if ehCfg.Namespace != "" {
		cfg["eventhubs_namespace"] = ehCfg.Namespace
	}
	if ehCfg.EventHub != "" {
		cfg["eventhubs_event_hub"] = ehCfg.EventHub
	}
	if ehCfg.ConnectionString != "" {
		cfg["eventhubs_connection_string"] = ehCfg.ConnectionString
	}
	if ehCfg.ConnectionStringSecret != "" {
		cfg["eventhubs_connection_string_secret"] = ehCfg.ConnectionStringSecret
	}
	if ehCfg.ConsumerGroup != "" {
		cfg["eventhubs_consumer_group"] = ehCfg.ConsumerGroup
	}
	if ehCfg.PartitionKey != "" {
		cfg["eventhubs_partition_key"] = ehCfg.PartitionKey
	}
	if ehCfg.PartitionID != "" {
		cfg["eventhubs_partition_id"] = ehCfg.PartitionID
	}
	if ehCfg.StartPosition != "" {
		cfg["eventhubs_start_position"] = ehCfg.StartPosition
	}
	if ehCfg.AuthType != "" {
		cfg["eventhubs_auth_type"] = ehCfg.AuthType
	}
	if ehCfg.TimeoutMs > 0 {
		cfg["eventhubs_timeout_ms"] = float64(ehCfg.TimeoutMs)
	}
	if ehCfg.Mock {
		cfg["eventhubs_mock"] = true
	}
}

func appendHTTPSecurityConfig(cfg map[string]any, script *dsl.Script) {
	httpCfg := script.Config.HTTP
	// TLS
	tls := httpCfg.TLS
	if tls.MinVersion != "" {
		cfg["tls_min_version"] = tls.MinVersion
	}
	if tls.MaxVersion != "" {
		cfg["tls_max_version"] = tls.MaxVersion
	}
	if tls.InsecureSkipVerify {
		cfg["tls_insecure_skip_verify"] = true
	}
	if tls.ClientCertFile != "" {
		cfg["tls_client_cert_file"] = tls.ClientCertFile
	}
	if tls.ClientKeyFile != "" {
		cfg["tls_client_key_file"] = tls.ClientKeyFile
	}
	if tls.CACertFile != "" {
		cfg["tls_ca_cert_file"] = tls.CACertFile
	}

	// Proxy
	if httpCfg.ProxyMode != "" {
		cfg["proxy_mode"] = httpCfg.ProxyMode
	}
	proxy := httpCfg.Proxy
	cfg["proxy_pac_url"] = proxy.PACURL
	if proxy.URL != "" {
		cfg["proxy_url"] = proxy.URL
	}
	// No proxy, System and PAC never authenticate to a proxy, and their
	// credential secrets are not required (dsl.HTTPProxyCredentialsActive), so
	// they are not handed to the runtime to resolve.
	if dsl.HTTPProxyCredentialsActive(httpCfg) {
		if proxy.Username != "" {
			cfg["proxy_username"] = proxy.Username
		}
		if proxy.Password != "" {
			cfg["proxy_password"] = proxy.Password
		}
	}
	if len(proxy.NoProxy) > 0 {
		cfg["proxy_no_proxy"] = proxy.NoProxy
	}

	// Auth
	auth := httpCfg.Auth
	if auth.Type != "" {
		cfg["auth_type"] = auth.Type
	}
	if auth.Username != "" {
		cfg["auth_username"] = auth.Username
	}
	if auth.Password != "" {
		cfg["auth_password"] = auth.Password
	}
	if auth.Token != "" {
		cfg["auth_token"] = auth.Token
	}
	if auth.Domain != "" {
		cfg["auth_domain"] = auth.Domain
	}
	if len(auth.Hosts) > 0 {
		cfg["auth_hosts"] = append([]string(nil), auth.Hosts...)
	}
}

// scriptUsesHTMLSteps reports whether any action is an HTML-mode step, so the
// HTTP protocol indexes pages only for scripts that need it.
func scriptUsesHTMLSteps(script *dsl.Script) bool {
	found := false
	_ = dslwalk.Walk(script, func(ref dslwalk.SurfaceRef) error {
		if ref.Action != nil {
			if _, ok := ref.Action.Params[httpprotocol.HTMLStepParam]; ok {
				found = true
			}
		}
		if params, ok := ref.Request["params"].(map[string]any); ok {
			if _, ok := params[httpprotocol.HTMLStepParam]; ok {
				found = true
			}
		}
		return nil
	})
	return found
}
