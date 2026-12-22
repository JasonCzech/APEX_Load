package api

import (
	"net/http"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	httpprotocol "github.com/jasonczech/apexload/pkg/protocol/http"
)

// dslActionCatalogResponse is the payload of GET /api/v1/dsl/actions: the
// declarative action-type catalog the dashboard editor uses for completion
// and field hints, and external tooling uses for schema-aware authoring.
// Serving it from the controller keeps the editor in lockstep with the
// running validator — no bundled schema to drift.
type dslActionCatalogResponse struct {
	Protocol     string           `json:"protocol,omitempty"`
	Protocols    []string         `json:"protocols"`
	CommonFields []dsl.FieldSpec  `json:"common_fields"`
	Actions      []dsl.ActionSpec `json:"actions"`
}

// handleListDSLActions returns the DSL action-type catalog. An optional
// ?protocol= query (e.g. "browser", "jms-solace") narrows the list to the
// action types valid for that script protocol, engine actions included
// where the validator accepts them.
func (s *Server) handleListDSLActions(w http.ResponseWriter, r *http.Request) {
	protocol := strings.TrimSpace(r.URL.Query().Get("protocol"))
	response := dslActionCatalogResponse{
		Protocol:     protocol,
		Protocols:    dsl.CatalogProtocolFamilies(),
		CommonFields: dsl.CommonActionFields(),
	}
	if protocol == "" {
		response.Actions = dsl.AllActionSpecs()
	} else {
		response.Actions = dsl.ActionSpecsForProtocol(protocol)
	}
	writeJSON(w, http.StatusOK, response)
}

// dslConfigDefaultsResponse is the payload of GET /api/v1/dsl/config-defaults: the
// load engine's built-in default ScriptConfig — the values the runtime applies when
// a script leaves a field unset. The dashboard's per-group runtime editor uses it as
// the lowest "inherited" layer so it can show the real effective value (never a
// blank placeholder) for fields a script does not set.
type dslConfigDefaultsResponse struct {
	Config dsl.ScriptConfig `json:"config"`
	// HTTPProxyModeDefault is the proxy mode of a script that sets neither
	// http.proxy_mode nor http.proxy.url: "none" or "system", from this
	// controller's APEXLOAD_HTTP_PROXY_MODE_DEFAULT. It is not part of Config,
	// because a proxy URL takes precedence over it. Generators read their own
	// environment, which deployments set to the same value.
	HTTPProxyModeDefault string `json:"http_proxy_mode_default"`
}

// handleConfigDefaults returns the engine's default ScriptConfig.
func (s *Server) handleConfigDefaults(w http.ResponseWriter, r *http.Request) {
	proxyMode, err := httpprotocol.DefaultProxyModeFromEnv()
	if err != nil {
		// Startup refuses an invalid value, so only an embedding host gets here.
		proxyMode = "none"
	}
	writeJSON(w, http.StatusOK, dslConfigDefaultsResponse{Config: dsl.DefaultScriptConfig(), HTTPProxyModeDefault: proxyMode})
}

// dslConfigCatalogResponse is the payload of GET /api/v1/dsl/config-catalog:
// the canonical 7-group taxonomy and per-field metadata for ScriptConfig.
type dslConfigCatalogResponse struct {
	Protocol string                `json:"protocol,omitempty"`
	Scope    string                `json:"scope,omitempty"`
	Groups   []dsl.ConfigGroupMeta `json:"groups"`
	Fields   []dsl.ConfigFieldMeta `json:"fields"`
	// Capabilities names the runtime override contracts this controller
	// honors, so a client (apexctl, an older dashboard tab) can check one
	// before relying on it. A controller that predates a contract omits it.
	Capabilities []string `json:"capabilities"`
}

// configCatalogCapabilityPartialRuntimeOverrides is the capability a
// controller advertises when it applies a runtime override row with a
// non-empty override_fields list path by path. A controller without it reads
// such a row as a v1 row and applies each section it carries whole.
const configCatalogCapabilityPartialRuntimeOverrides = "runtime_overrides_partial"

// configCatalogCapabilities lists the runtime override contracts this
// controller honors.
func configCatalogCapabilities() []string {
	return []string{configCatalogCapabilityPartialRuntimeOverrides}
}

// handleConfigCatalog returns the canonical ScriptConfig field metadata catalog.
// Optional ?protocol= and ?scope= query parameters filter the returned fields;
// a scope outside import, author, debug and scenario is a 400.
func (s *Server) handleConfigCatalog(w http.ResponseWriter, r *http.Request) {
	protocol := strings.TrimSpace(r.URL.Query().Get("protocol"))
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if !dsl.ValidConfigScope(scope) {
		writeError(w, http.StatusBadRequest, "scope must be one of import, author, debug or scenario")
		return
	}
	fields := dsl.ConfigCatalogForFilter(protocol, scope)
	if fields == nil {
		fields = []dsl.ConfigFieldMeta{}
	}
	writeJSON(w, http.StatusOK, dslConfigCatalogResponse{
		Protocol:     protocol,
		Scope:        scope,
		Groups:       dsl.ConfigGroups(),
		Fields:       fields,
		Capabilities: configCatalogCapabilities(),
	})
}

// dslParameterCatalogResponse is the payload of GET /api/v1/dsl/parameter-catalog:
// the parameter types, the fields each type uses, and the data source fields.
type dslParameterCatalogResponse struct {
	Types            []dsl.ParameterTypeMeta   `json:"types"`
	Fields           []dsl.ParameterFieldMeta  `json:"fields"`
	DataSourceFields []dsl.DataSourceFieldMeta `json:"data_source_fields"`
}

// handleParameterCatalog returns the canonical parameter contract.
func (s *Server) handleParameterCatalog(w http.ResponseWriter, r *http.Request) {
	catalog := dsl.ParameterCatalog()
	writeJSON(w, http.StatusOK, dslParameterCatalogResponse{
		Types:            catalog.Types,
		Fields:           catalog.Fields,
		DataSourceFields: catalog.DataSourceFields,
	})
}

// browserEmulationCatalogResponse is the payload of
// GET /api/v1/dsl/browser-emulation-catalog: the curated browser identities
// (types, versions, platforms, languages) the Browser Emulation runtime tab
// offers for its "specific browser" dropdowns. Serving the catalog from the
// controller keeps the editor in lockstep with the replay-time User-Agent
// resolution — no bundled list to drift.
type browserEmulationCatalogResponse struct {
	Browsers  []dsl.BrowserEmulationCatalogEntry `json:"browsers"`
	Platforms []dsl.BrowserEmulationPlatform     `json:"platforms"`
	Languages []dsl.BrowserEmulationLanguage     `json:"languages"`
}

// handleBrowserEmulationCatalog returns the browser-emulation catalog.
func (s *Server) handleBrowserEmulationCatalog(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, browserEmulationCatalogResponse{
		Browsers:  dsl.BrowserEmulationCatalog(),
		Platforms: dsl.BrowserEmulationPlatforms(),
		Languages: dsl.BrowserEmulationLanguages(),
	})
}

// dslHelpCatalogResponse is the payload of GET /api/v1/dsl/help-catalog: the
// domain-rich contextual documentation for runtime config fields, structural
// DSL keywords across all scopes, and template namespaces/functions.
type dslHelpCatalogResponse struct {
	ConfigFields []dsl.ConfigFieldRichHelp `json:"config_fields"`
	Keywords     []dsl.DSLKeywordHelp      `json:"keywords"`
	Templates    []dsl.DSLTemplateHelp     `json:"templates"`
}

// handleDSLHelpCatalog returns the complete contextual help documentation
// catalog for runtime settings, DSL keywords across all structural scopes,
// and template namespaces/functions.
func (s *Server) handleDSLHelpCatalog(w http.ResponseWriter, r *http.Request) {
	catalog := dsl.HelpCatalog()
	writeJSON(w, http.StatusOK, dslHelpCatalogResponse{
		ConfigFields: catalog.ConfigFields,
		Keywords:     catalog.Keywords,
		Templates:    catalog.Templates,
	})
}
