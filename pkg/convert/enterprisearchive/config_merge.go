package enterprisearchive

// config_merge.go — split from converter.go (same package, behavior-preserving).

import (
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func mergeScriptConfig(dst *dsl.ScriptConfig, src *dsl.ScriptConfig) {
	if dst == nil || src == nil {
		return
	}
	if src.ThinkTime.Type != "" || src.ThinkTime.MeanMs != 0 || src.ThinkTime.StdMs != 0 || src.ThinkTime.MinMs != 0 || src.ThinkTime.MaxMs != 0 || src.ThinkTime.Multiplier != 0 || src.ThinkTime.LimitMs != 0 || src.ThinkTime.Ignore {
		if src.ThinkTime.Type != "" {
			dst.ThinkTime.Type = src.ThinkTime.Type
			dst.ThinkTime.MinPercent = src.ThinkTime.MinPercent
			dst.ThinkTime.MaxPercent = src.ThinkTime.MaxPercent
		}
		if src.ThinkTime.MeanMs != 0 {
			dst.ThinkTime.MeanMs = src.ThinkTime.MeanMs
		}
		if src.ThinkTime.StdMs != 0 {
			dst.ThinkTime.StdMs = src.ThinkTime.StdMs
		}
		if src.ThinkTime.MinMs != 0 {
			dst.ThinkTime.MinMs = src.ThinkTime.MinMs
		}
		if src.ThinkTime.MaxMs != 0 {
			dst.ThinkTime.MaxMs = src.ThinkTime.MaxMs
		}
		if src.ThinkTime.Multiplier != 0 {
			dst.ThinkTime.Multiplier = src.ThinkTime.Multiplier
		}
		if src.ThinkTime.LimitMs != 0 {
			dst.ThinkTime.LimitMs = src.ThinkTime.LimitMs
		}
		if src.ThinkTime.Ignore {
			dst.ThinkTime.Ignore = true
		}
	}
	if !isEmptyPacingConfig(src.Pacing) {
		dst.Pacing = src.Pacing
	}
	if !isEmptyRunLogicConfig(src.RunLogic) {
		runLogic := src.RunLogic
		runLogic.ActionSequence = cloneStrings(src.RunLogic.ActionSequence)
		runLogic.Blocks = cloneRunLogicBlocks(src.RunLogic.Blocks)
		dst.RunLogic = runLogic
	}
	if !isEmptyLogConfig(src.Log) {
		logCfg := src.Log
		logCfg.ExtendedOptions = cloneStrings(src.Log.ExtendedOptions)
		logCfg.RedactRunEvidence = cloneRuntimeBoolPointer(src.Log.RedactRunEvidence)
		dst.Log = logCfg
	}
	if !isEmptyHTTPConfig(src.HTTP) {
		dst.HTTP = src.HTTP
	}
	if !isEmptyBrowserConfig(src.Browser) {
		dst.Browser = cloneBrowserConfig(src.Browser)
	}
	if !isEmptyErrorHandlingConfig(src.ErrorHandling) {
		errHandling := src.ErrorHandling
		errHandling.ContinueOnError = cloneRuntimeBoolPointer(src.ErrorHandling.ContinueOnError)
		errHandling.FailTransactionOnErrorMessage = cloneRuntimeBoolPointer(src.ErrorHandling.FailTransactionOnErrorMessage)
		if src.ErrorHandling.RetryOn != nil {
			errHandling.RetryOn = append([]string{}, src.ErrorHandling.RetryOn...)
		}
		dst.ErrorHandling = errHandling
	}
	if !isEmptyWebRuntimeConfig(src.WebRuntime) {
		// Runtime files own transport/simulation settings, while source actions
		// contribute ordered global checks and compatibility attributes. Preserve
		// both instead of replacing the action-derived evidence wholesale.
		contentChecks := cloneContentCheckConfigs(dst.WebRuntime.ContentChecks)
		attributes := cloneStringMap(dst.WebRuntime.AdditionalAttributes)
		dst.WebRuntime = cloneWebRuntimeConfig(src.WebRuntime)
		dst.WebRuntime.ContentChecks = append(dst.WebRuntime.ContentChecks, contentChecks...)
		if len(attributes) > 0 && dst.WebRuntime.AdditionalAttributes == nil {
			dst.WebRuntime.AdditionalAttributes = map[string]string{}
		}
		for key, value := range attributes {
			if _, exists := dst.WebRuntime.AdditionalAttributes[key]; !exists {
				dst.WebRuntime.AdditionalAttributes[key] = value
			}
		}
	}
	if src.Results.MessageDetail != nil {
		detail := *src.Results.MessageDetail
		detail.IncludeResources = cloneRuntimeBoolPointer(detail.IncludeResources)
		dst.Results.MessageDetail = &detail
	}
	if src.BrowserEmulation != nil {
		dst.BrowserEmulation = cloneBrowserEmulationConfig(src.BrowserEmulation)
	}
}

// mergeJavaVuserApplicableScriptConfig merges only protocol-neutral runtime
// settings onto a java_vuser script so stock VuGen [WEB]/[Browser Emulation]
// boilerplate in default.cfg does not populate native HTTP config fields that
// the JVM runner never executes.
func mergeJavaVuserApplicableScriptConfig(dst *dsl.ScriptConfig, src *dsl.ScriptConfig) {
	if dst == nil || src == nil {
		return
	}
	if src.ThinkTime.Type != "" || src.ThinkTime.MeanMs != 0 || src.ThinkTime.StdMs != 0 || src.ThinkTime.MinMs != 0 || src.ThinkTime.MaxMs != 0 || src.ThinkTime.Multiplier != 0 || src.ThinkTime.LimitMs != 0 || src.ThinkTime.Ignore {
		if src.ThinkTime.Type != "" {
			dst.ThinkTime.Type = src.ThinkTime.Type
			dst.ThinkTime.MinPercent = src.ThinkTime.MinPercent
			dst.ThinkTime.MaxPercent = src.ThinkTime.MaxPercent
		}
		if src.ThinkTime.MeanMs != 0 {
			dst.ThinkTime.MeanMs = src.ThinkTime.MeanMs
		}
		if src.ThinkTime.StdMs != 0 {
			dst.ThinkTime.StdMs = src.ThinkTime.StdMs
		}
		if src.ThinkTime.MinMs != 0 {
			dst.ThinkTime.MinMs = src.ThinkTime.MinMs
		}
		if src.ThinkTime.MaxMs != 0 {
			dst.ThinkTime.MaxMs = src.ThinkTime.MaxMs
		}
		if src.ThinkTime.Multiplier != 0 {
			dst.ThinkTime.Multiplier = src.ThinkTime.Multiplier
		}
		if src.ThinkTime.LimitMs != 0 {
			dst.ThinkTime.LimitMs = src.ThinkTime.LimitMs
		}
		if src.ThinkTime.Ignore {
			dst.ThinkTime.Ignore = true
		}
	}
	if !isEmptyPacingConfig(src.Pacing) {
		dst.Pacing = src.Pacing
	}
	if !isEmptyRunLogicConfig(src.RunLogic) {
		runLogic := src.RunLogic
		runLogic.ActionSequence = cloneStrings(src.RunLogic.ActionSequence)
		runLogic.Blocks = cloneRunLogicBlocks(src.RunLogic.Blocks)
		dst.RunLogic = runLogic
	}
	if src.Log.ErrorBufferBytes != 0 {
		dst.Log.ErrorBufferBytes = src.Log.ErrorBufferBytes
	}
	if src.Log.Level != "" {
		dst.Log.Level = src.Log.Level
	}
	if src.Log.OnErrorOnly {
		dst.Log.OnErrorOnly = true
	}
	if len(src.Log.ExtendedOptions) > 0 {
		dst.Log.ExtendedOptions = cloneStrings(src.Log.ExtendedOptions)
	}
	if src.Log.RedactRunEvidence != nil {
		dst.Log.RedactRunEvidence = cloneRuntimeBoolPointer(src.Log.RedactRunEvidence)
	}
	if src.ErrorHandling.ContinueOnError != nil {
		dst.ErrorHandling.ContinueOnError = cloneRuntimeBoolPointer(src.ErrorHandling.ContinueOnError)
	}
	if src.ErrorHandling.FailTransactionOnErrorMessage != nil &&
		(dst.ErrorHandling.FailTransactionOnErrorMessage != nil || *src.ErrorHandling.FailTransactionOnErrorMessage) {
		dst.ErrorHandling.FailTransactionOnErrorMessage = cloneRuntimeBoolPointer(src.ErrorHandling.FailTransactionOnErrorMessage)
	}
	if src.ErrorHandling.MaxRetries != 0 {
		dst.ErrorHandling.MaxRetries = src.ErrorHandling.MaxRetries
	}
	if src.ErrorHandling.RetryDelayMs != 0 {
		dst.ErrorHandling.RetryDelayMs = src.ErrorHandling.RetryDelayMs
	}
	if src.ErrorHandling.RetryBackoff != "" {
		dst.ErrorHandling.RetryBackoff = src.ErrorHandling.RetryBackoff
	}
	if src.ErrorHandling.RetryOn != nil {
		dst.ErrorHandling.RetryOn = append([]string{}, src.ErrorHandling.RetryOn...)
	}
	if src.ErrorHandling.HonorRetryAfter {
		dst.ErrorHandling.HonorRetryAfter = true
	}
	if src.ErrorHandling.RetryAfterMaxMs != 0 {
		dst.ErrorHandling.RetryAfterMaxMs = src.ErrorHandling.RetryAfterMaxMs
	}
}

func cloneFloat64Pointer(src *float64) *float64 {
	if src == nil {
		return nil
	}
	v := *src
	return &v
}

func cloneBrowserConfig(src dsl.BrowserConfig) dsl.BrowserConfig {
	clone := src
	clone.CaptureDocumentMetrics = cloneRuntimeBoolPointer(src.CaptureDocumentMetrics)
	clone.CaptureInteractions = cloneRuntimeBoolPointer(src.CaptureInteractions)
	clone.Headless = cloneRuntimeBoolPointer(src.Headless)
	clone.TouchMode = cloneRuntimeBoolPointer(src.TouchMode)
	clone.ClientMetrics = cloneRuntimeBoolPointer(src.ClientMetrics)
	clone.Traceparent = cloneRuntimeBoolPointer(src.Traceparent)
	clone.CacheEnabled = cloneRuntimeBoolPointer(src.CacheEnabled)
	clone.CacheContentURLs = cloneRuntimeBoolPointer(src.CacheContentURLs)
	clone.CheckNewerVersions = cloneRuntimeBoolPointer(src.CheckNewerVersions)
	clone.NewUserPerIter = cloneRuntimeBoolPointer(src.NewUserPerIter)
	clone.EPTCalibration = cloneRuntimeBoolPointer(src.EPTCalibration)
	clone.Geolocation = dsl.BrowserGeolocation{
		Latitude:  cloneFloat64Pointer(src.Geolocation.Latitude),
		Longitude: cloneFloat64Pointer(src.Geolocation.Longitude),
		Accuracy:  cloneFloat64Pointer(src.Geolocation.Accuracy),
	}
	if src.ClientCertificates != nil {
		clone.ClientCertificates = append([]dsl.BrowserClientCertificate{}, src.ClientCertificates...)
	}
	if src.Session != nil {
		session := *src.Session
		if src.Session.Identities != nil {
			session.Identities = append([]dsl.BrowserIdentity{}, src.Session.Identities...)
		}
		if src.Session.JWT != nil {
			jwt := *src.Session.JWT
			session.JWT = &jwt
		}
		clone.Session = &session
	}
	return clone
}

func cloneRunLogicBlocks(src []dsl.RunLogicBlock) []dsl.RunLogicBlock {
	if len(src) == 0 {
		return nil
	}
	out := make([]dsl.RunLogicBlock, len(src))
	for i, block := range src {
		out[i] = cloneRunLogicBlock(block)
	}
	return out
}

func cloneRunLogicBlock(block dsl.RunLogicBlock) dsl.RunLogicBlock {
	clone := block
	if len(block.Children) > 0 {
		clone.Children = make([]dsl.RunLogicChild, len(block.Children))
		for i, child := range block.Children {
			clone.Children[i] = child
			if child.Block != nil {
				nested := cloneRunLogicBlock(*child.Block)
				clone.Children[i].Block = &nested
			}
		}
	}
	return clone
}

func cloneWebRuntimeConfig(src dsl.WebRuntimeConfig) dsl.WebRuntimeConfig {
	clone := src
	clone.AdditionalAttributes = cloneStringMap(src.AdditionalAttributes)
	clone.DownloadFilters.Hosts = append([]string(nil), src.DownloadFilters.Hosts...)
	clone.ContentChecks = cloneContentCheckConfigs(src.ContentChecks)
	clone.DataFormatting.Chain = append([]dsl.DFETransform(nil), src.DataFormatting.Chain...)
	for index := range clone.DataFormatting.Chain {
		clone.DataFormatting.Chain[index].Options = cloneStringMap(src.DataFormatting.Chain[index].Options)
	}
	clone.SourceIPs = append([]string(nil), src.SourceIPs...)
	clone.NetworkProfiles = append([]dsl.NetworkProfileWeight(nil), src.NetworkProfiles...)
	return clone
}

func cloneContentCheckConfigs(src []dsl.ContentCheckConfig) []dsl.ContentCheckConfig {
	if len(src) == 0 {
		return nil
	}
	clone := append([]dsl.ContentCheckConfig(nil), src...)
	for index := range clone {
		clone[index].FailIfFound = cloneRuntimeBoolPointer(src[index].FailIfFound)
	}
	return clone
}

func cloneBrowserEmulationConfig(src *dsl.BrowserEmulationConfig) *dsl.BrowserEmulationConfig {
	if src == nil {
		return nil
	}
	clone := *src
	if src.Cache != nil {
		cache := dsl.BrowserCacheSimulationConfig{
			SimulateCache:        cloneRuntimeBoolPointer(src.Cache.SimulateCache),
			CacheContentURLs:     cloneRuntimeBoolPointer(src.Cache.CacheContentURLs),
			CheckNewerVersions:   cloneRuntimeBoolPointer(src.Cache.CheckNewerVersions),
			NewUserEachIteration: cloneRuntimeBoolPointer(src.Cache.NewUserEachIteration),
			ClearCacheForNewUser: cloneRuntimeBoolPointer(src.Cache.ClearCacheForNewUser),
			SimulatePrefetch:     cloneRuntimeBoolPointer(src.Cache.SimulatePrefetch),
			DownloadNonHTML:      cloneRuntimeBoolPointer(src.Cache.DownloadNonHTML),
		}
		clone.Cache = &cache
	}
	return &clone
}

// mergeJavaVuserVMSettings copies only source-owned Java VM settings. Runner
// enablement, command, harness, work directory, and capacity remain operator
// owned, and imported settings must not replace the runner draft defaults.
func mergeJavaVuserVMSettings(dst *dsl.JavaVuserConfig, src dsl.JavaVuserConfig) {
	if dst == nil {
		return
	}
	if src.JDKSelection != "" {
		dst.JDKSelection = src.JDKSelection
	}
	if src.JDKHome != "" {
		dst.JDKHome = src.JDKHome
	}
	if len(src.AdditionalVMParameters) > 0 {
		dst.AdditionalVMParameters = append([]string(nil), src.AdditionalVMParameters...)
	}
	if src.UseXBootClasspath != nil {
		dst.UseXBootClasspath = cloneRuntimeBoolPointer(src.UseXBootClasspath)
	}
	if src.DedicatedClassLoader != nil {
		dst.DedicatedClassLoader = cloneRuntimeBoolPointer(src.DedicatedClassLoader)
	}
	if len(src.Classpath) > 0 {
		dst.Classpath = append([]string(nil), src.Classpath...)
	}
	if len(src.ClasspathAssets) > 0 {
		dst.ClasspathAssets = append([]dsl.JavaClasspathAsset(nil), src.ClasspathAssets...)
	}
	if src.SkipParameterEvaluation != nil {
		dst.SkipParameterEvaluation = cloneRuntimeBoolPointer(src.SkipParameterEvaluation)
	}
}

func mergeJavaVuserRuntimeSettingsIntoResult(result *ConvertResult, src *dsl.ScriptConfig) {
	if result == nil || src == nil {
		return
	}
	for _, script := range result.effectiveScripts() {
		if script == nil || !strings.EqualFold(strings.TrimSpace(script.Protocol), "java_vuser") {
			continue
		}
		mergeJavaVuserVMSettings(&script.Config.JavaVuser, src.JavaVuser)
	}
}

func isEmptyPacingConfig(cfg dsl.PacingConfig) bool {
	return cfg.Type == "" && cfg.DelayMs == 0 && cfg.MinDelayMs == 0 && cfg.MaxDelayMs == 0 && cfg.IntervalMs == 0 && cfg.MinIntervalMs == 0 && cfg.MaxIntervalMs == 0 && cfg.TPS == 0
}

func isEmptyRunLogicConfig(cfg dsl.RunLogicConfig) bool {
	return cfg.Iterations == 0 && cfg.AutoTransactions == "" && cfg.BlockScheduling == "" && len(cfg.ActionSequence) == 0 && len(cfg.Blocks) == 0
}

func isEmptyLogConfig(cfg dsl.LogConfig) bool {
	return cfg.ErrorBufferBytes == 0 && cfg.MaxResponseBytes == 0 && cfg.Level == "" && !cfg.OnErrorOnly && len(cfg.ExtendedOptions) == 0 && cfg.RedactRunEvidence == nil
}

func isEmptyHTTPConfig(cfg dsl.HTTPConfig) bool {
	return cfg.ReceiveBufferBytes == 0 && cfg.MaxMetaRefresh == 0 && cfg.ContentCheckErrorLimit == 0 && cfg.HTTPErrorsAsWarnings == nil && cfg.FailNonCriticalResources == nil && cfg.ResourceTimeoutAsWarning == nil && cfg.LegacyHTMLChecks == nil && cfg.DNSCache == nil && cfg.AuthDelayMs == 0 && cfg.PageTimeoutMs == 0 && cfg.IPVersion == "" && cfg.CacheMaxUnusedIterations == 0 && len(cfg.CacheExcludedMIMETypes) == 0 && cfg.HTMLParseMode == "" && len(cfg.HTMLExcludedMIMETypes) == 0 && cfg.AuraRecordedFailures == "" && cfg.ConnectTimeoutMs == 0 && cfg.RequestTimeoutMs == 0 && cfg.TLSTimeoutMs == 0 && cfg.IdleTimeoutMs == 0 && cfg.Version == "" && cfg.MaxConnsPerHost == 0 && cfg.MaxIdleConns == 0 && cfg.KeepAlive == nil && cfg.ProxyMode == "" && cfg.UserAgent == "" && cfg.AcceptEncoding == "" && cfg.AcceptLanguage == "" && cfg.MaxRedirects == nil && len(cfg.DefaultHeaders) == 0 && cfg.Proxy.PACURL == "" && cfg.Proxy.URL == "" && cfg.Proxy.Username == "" && cfg.Proxy.Password == "" && len(cfg.Proxy.NoProxy) == 0 && cfg.Auth.Type == "" && cfg.Auth.Username == "" && cfg.Auth.Password == "" && cfg.Auth.Token == "" && cfg.Auth.Domain == "" && len(cfg.Auth.Hosts) == 0 && cfg.TLS.MinVersion == "" && cfg.TLS.MaxVersion == "" && !cfg.TLS.InsecureSkipVerify && cfg.TLS.ClientCertFile == "" && cfg.TLS.ClientKeyFile == "" && cfg.TLS.CACertFile == ""
}

func isEmptyBrowserConfig(cfg dsl.BrowserConfig) bool {
	return cfg.CaptureDocumentMetrics == nil && cfg.CaptureInteractions == nil && cfg.StorageState == "" && cfg.SystemLanguage == "" && cfg.AvailableScreenWidth == 0 && cfg.AvailableScreenHeight == 0 && cfg.Engine == "" && cfg.Headless == nil && cfg.SlowMoMs == 0 && cfg.UserAgent == "" && cfg.Locale == "" && cfg.Timezone == "" && cfg.DeviceProfile == "" && cfg.TouchMode == nil && cfg.Orientation == "" && cfg.ClientMetrics == nil && !cfg.ExperienceCanary && cfg.QUIC == "" && cfg.Traceparent == nil && cfg.HARCapture == "" && cfg.HARCapturePolicy == "" && cfg.HARSLAThresholdMs == 0 && cfg.HARArtifactDir == "" && cfg.CaptureScreenshots == "" && cfg.CacheEnabled == nil && cfg.CacheContentURLs == nil && cfg.CheckNewerVersions == nil && cfg.NewUserPerIter == nil && cfg.DownloadResources == "" && cfg.Viewport.Width == 0 && cfg.Viewport.Height == 0 && cfg.Geolocation.Latitude == nil && cfg.Geolocation.Longitude == nil && cfg.Geolocation.Accuracy == nil && cfg.HTTPCredentials == (dsl.BrowserHTTPCredentials{}) && cfg.Proxy == (dsl.BrowserProxyConfig{}) && len(cfg.ClientCertificates) == 0 && cfg.ReviewPolicy == (dsl.BrowserReviewPolicy{}) && cfg.Session == nil && cfg.EPTCalibration == nil
}

func isEmptyErrorHandlingConfig(cfg dsl.ErrorHandlingConfig) bool {
	return cfg.FailTransactionOnErrorMessage == nil && cfg.ContinueOnError == nil && cfg.MaxRetries == 0 && cfg.RetryDelayMs == 0 && cfg.RetryBackoff == "" && cfg.RetryOn == nil && !cfg.HonorRetryAfter && cfg.RetryAfterMaxMs == 0 && !cfg.SnapshotOnError
}

func isEmptyWebRuntimeConfig(cfg dsl.WebRuntimeConfig) bool {
	return len(cfg.AdditionalAttributes) == 0 && cfg.DownloadFilters.Mode == "" && len(cfg.DownloadFilters.Hosts) == 0 && len(cfg.ContentChecks) == 0 && cfg.NetworkSimulation.Mode == "" && cfg.NetworkSimulation.Preset == "" && cfg.NetworkSimulation.BandwidthKbps == 0 && cfg.NetworkSimulation.LatencyMs == 0 && cfg.NetworkSimulation.JitterMs == 0 && cfg.NetworkSimulation.PacketLossPct == 0 && cfg.Streaming.Mode == "" && cfg.Streaming.BufferSizeSeconds == 0 && cfg.Streaming.FixedBitrateKbps == 0 && cfg.Streaming.BandwidthEstimation == "" && !cfg.DataFormatting.AutoDetect && len(cfg.DataFormatting.Chain) == 0 && len(cfg.SourceIPs) == 0 && len(cfg.NetworkProfiles) == 0
}
