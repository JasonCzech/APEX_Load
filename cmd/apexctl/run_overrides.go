package main

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/jasonczech/apexload/pkg/credential"
	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/engine"
	"github.com/jasonczech/apexload/pkg/scrub"
)

var cliEnvPattern = regexp.MustCompile(`\{\{\s*env\.([^{}\s]+)\s*\}\}`)

type uploadScriptWrapper struct {
	Script *dsl.Script `json:"script"`
}

func loadScriptForRun(path string, args runArgs) (*dsl.Script, error) {
	script, err := dsl.ParseFile(path)
	if err != nil {
		return nil, err
	}
	return applyRuntimeOverrides(script, args)
}

func loadScriptSnapshotForRun(path string, data []byte, args runArgs) (*dsl.Script, error) {
	script, err := dsl.ParseFileSnapshot(path, data)
	if err != nil {
		return nil, err
	}
	return applyRuntimeOverrides(script, args)
}

func applyRuntimeOverrides(script *dsl.Script, args runArgs) (*dsl.Script, error) {
	if script == nil {
		return nil, fmt.Errorf("script is required")
	}
	cloned, err := cloneScript(script)
	if err != nil {
		return nil, err
	}
	if len(args.env) > 0 {
		payload, err := json.Marshal(cloned)
		if err != nil {
			return nil, fmt.Errorf("marshal script for overrides: %w", err)
		}
		var generic any
		if err := json.Unmarshal(payload, &generic); err != nil {
			return nil, fmt.Errorf("prepare script overrides: %w", err)
		}
		generic = replaceEnvTemplates(generic, args.env)
		payload, err = json.Marshal(generic)
		if err != nil {
			return nil, fmt.Errorf("marshal overridden script: %w", err)
		}
		var overridden dsl.Script
		if err := json.Unmarshal(payload, &overridden); err != nil {
			return nil, fmt.Errorf("decode overridden script: %w", err)
		}
		cloned = &overridden
	}
	if args.baseURL != "" {
		cloned.Config.BaseURL = args.baseURL
	}
	return cloned, nil
}

func cloneScript(script *dsl.Script) (*dsl.Script, error) {
	payload, err := json.Marshal(script)
	if err != nil {
		return nil, fmt.Errorf("clone script: %w", err)
	}
	var cloned dsl.Script
	if err := json.Unmarshal(payload, &cloned); err != nil {
		return nil, fmt.Errorf("clone script: %w", err)
	}
	return &cloned, nil
}

func replaceEnvTemplates(value any, overrides map[string]string) any {
	switch typed := value.(type) {
	case string:
		return cliEnvPattern.ReplaceAllStringFunc(typed, func(token string) string {
			match := cliEnvPattern.FindStringSubmatch(token)
			if len(match) != 2 {
				return token
			}
			key := strings.TrimSpace(match[1])
			if replacement, ok := overrides[key]; ok {
				return replacement
			}
			return token
		})
	case []any:
		resolved := make([]any, len(typed))
		for i := range typed {
			resolved[i] = replaceEnvTemplates(typed[i], overrides)
		}
		return resolved
	case map[string]any:
		resolved := make(map[string]any, len(typed))
		for key, item := range typed {
			resolved[key] = replaceEnvTemplates(item, overrides)
		}
		return resolved
	default:
		return value
	}
}

func marshalScriptForUpload(script *dsl.Script) ([]byte, error) {
	payload, err := json.Marshal(uploadScriptWrapper{Script: script})
	if err != nil {
		return nil, fmt.Errorf("marshal upload script: %w", err)
	}
	return payload, nil
}

func parseEnvAssignment(raw string) (string, string, bool) {
	key, value, ok := strings.Cut(raw, "=")
	key = strings.TrimSpace(key)
	if !ok || key == "" {
		return "", "", false
	}
	return key, value, true
}

// cliRuntimeSettingsOverride mirrors the controller's RuntimeSettingsOverride
// (pkg/api/runner.go), which the CLI cannot import. It is used to check the
// JSON's types and field names and to find the credentials it carries; the
// controller receives the operator's JSON object as written.
// TestCLIRuntimeSettingsOverrideMirrorsControllerFields keeps the field sets
// equal.
type cliRuntimeSettingsOverride struct {
	Results          *dsl.ResultsConfig           `json:"results,omitempty"`
	WebSocket        *dsl.WebSocketConfig         `json:"websocket,omitempty"`
	Iterations       *int                         `json:"iterations,omitempty"`
	Pacing           *dsl.PacingConfig            `json:"pacing,omitempty"`
	ThinkTime        *dsl.ThinkTimeConfig         `json:"think_time,omitempty"`
	ErrorHandling    *dsl.ErrorHandlingConfig     `json:"error_handling,omitempty"`
	TransactionSLA   *dsl.TransactionSLAConfig    `json:"transaction_sla,omitempty"`
	Log              *dsl.LogConfig               `json:"log,omitempty"`
	RunLogic         *dsl.RunLogicConfig          `json:"run_logic,omitempty"`
	HTTP             *dsl.HTTPConfig              `json:"http,omitempty"`
	WebRuntime       *dsl.WebRuntimeConfig        `json:"web_runtime,omitempty"`
	SOAP             *dsl.SOAPConfig              `json:"soap,omitempty"`
	JavaVuser        *cliRuntimeJavaVuserOverride `json:"java_vuser,omitempty"`
	BrowserConfig    *dsl.BrowserConfig           `json:"browser_config,omitempty"`
	Browser          *cliRuntimeBrowserOverride   `json:"browser,omitempty"`
	BrowserEmulation *dsl.BrowserEmulationConfig  `json:"browser_emulation,omitempty"`
	Kafka            *dsl.KafkaConfig             `json:"kafka,omitempty"`
	JMS              *dsl.JMSConfig               `json:"jms,omitempty"`
	EventHubs        *dsl.EventHubsConfig         `json:"eventhubs,omitempty"`
	GRPC             *dsl.GRPCConfig              `json:"grpc,omitempty"`
	Database         *dsl.DatabaseConfig          `json:"database,omitempty"`
	Network          *dsl.NetworkConfig           `json:"network,omitempty"`
	Appium           *dsl.AppiumConfig            `json:"appium,omitempty"`
	JavaHTTP         *dsl.JavaHTTPConfig          `json:"java_http,omitempty"`
	LogLevel         string                       `json:"log_level,omitempty"`
	AutoTransactions string                       `json:"auto_transactions,omitempty"`
	BaseURL          string                       `json:"base_url,omitempty"`
	Env              map[string]string            `json:"env,omitempty"`
	RedactionRules   []engine.RedactionRule       `json:"redaction_rules,omitempty"`
	OverrideFields   []string                     `json:"override_fields,omitempty"`
}

// cliRuntimeJavaVuserOverride mirrors the controller's RuntimeJavaVuserOverride.
type cliRuntimeJavaVuserOverride struct {
	JDKSelection            string   `json:"jdk_selection,omitempty"`
	JDKHome                 string   `json:"jdk_home,omitempty"`
	AdditionalVMParameters  []string `json:"additional_vm_parameters,omitempty"`
	Classpath               []string `json:"classpath,omitempty"`
	UseXBootClasspath       *bool    `json:"use_xbootclasspath,omitempty"`
	DedicatedClassLoader    *bool    `json:"dedicated_class_loader,omitempty"`
	SkipParameterEvaluation *bool    `json:"skip_parameter_evaluation,omitempty"`
	JVMSharing              string   `json:"jvm_sharing,omitempty"`
	VUsersPerJVM            int      `json:"vusers_per_jvm,omitempty"`
	StartupTimeoutMs        int      `json:"startup_timeout_ms,omitempty"`
	ActionTimeoutMs         int      `json:"action_timeout_ms,omitempty"`
	ParamLeftBrace          string   `json:"param_left_brace,omitempty"`
	ParamRightBrace         string   `json:"param_right_brace,omitempty"`
}

// cliRuntimeBrowserOverride mirrors the controller's RuntimeBrowserOverride.
type cliRuntimeBrowserOverride struct {
	Headless      *bool  `json:"headless,omitempty"`
	DeviceProfile string `json:"device_profile,omitempty"`
	TouchMode     *bool  `json:"touch_mode,omitempty"`
	Orientation   string `json:"orientation,omitempty"`
}

// cliRuntimeOverrides is a validated --runtime-overrides(-file) value.
type cliRuntimeOverrides struct {
	// raw is the operator's JSON object, compacted; it is sent to the
	// controller as the created run's runtime_settings.
	raw    json.RawMessage
	parsed cliRuntimeSettingsOverride
	// unknownFields are the paths of the fields this apexctl does not know,
	// kept only under --allow-unknown-runtime-overrides (otherwise they are
	// refused). A controller that does not know a field refuses the create
	// (an older one ignores it), so runTest warns about each one.
	unknownFields []string
	// unvaluedFields are the override_fields entries the object gives no
	// value: the controller copies that absence, so the run clears the
	// script's value there, and runTest says so.
	unvaluedFields []string
	// credentials are the credential values the overrides carry; the
	// controller stores them as platform secrets, and the CLI keeps them out
	// of everything it prints.
	credentials []string
}

// runtimeOverrideSource is what the run flags gave for the overrides. A flag
// counts as given when it is on the command line, whatever its value, so a
// blank value is refused instead of read as "no overrides".
type runtimeOverrideSource struct {
	inline       string
	inlineGiven  bool
	path         string
	pathGiven    bool
	allowUnknown bool
}

const runtimeOverrideReservedSecretPrefix = "APEX_RUNTIME_OVERRIDE_"

// maxRuntimeOverridesBytes bounds a --runtime-overrides(-file) value; a
// runtime settings object is a few kilobytes.
const maxRuntimeOverridesBytes = 4 << 20

// runtimeOverridesStdin is where --runtime-overrides-file - reads from.
var runtimeOverridesStdin io.Reader = os.Stdin

var cliRuntimeOverrideSecretReferencePattern = regexp.MustCompile(`\{\{\s*secret\.\s*(` + engine.LogicalSecretNameInputPattern + `)` + engine.SecretBoundValueSuffixPattern + `\s*\}\}`)

// PARITY: pkg/api runtimeOverrideExactSecretPattern (group 2 is the bound
// value name of a {{secret.NAME:field}} reference).
var cliRuntimeOverrideExactSecretPattern = regexp.MustCompile(`^\{\{\s*secret\.(` + engine.LogicalSecretNameInputPattern + `)(?::(` + credential.BoundValueNameInputPattern + `))?\s*\}\}$`)

// loadRuntimeOverrides reads --runtime-overrides or --runtime-overrides-file
// (a path of - reads standard input). It returns nil when neither flag was
// given.
func loadRuntimeOverrides(source runtimeOverrideSource) (*cliRuntimeOverrides, error) {
	if source.inlineGiven && source.pathGiven {
		return nil, fmt.Errorf("use --runtime-overrides or --runtime-overrides-file, not both")
	}
	flagName := "--runtime-overrides"
	var data []byte
	switch {
	case source.pathGiven:
		flagName = "--runtime-overrides-file"
		path := strings.TrimSpace(source.path)
		if path == "" {
			return nil, fmt.Errorf("--runtime-overrides-file needs a path (- reads standard input); omit the flag for no overrides")
		}
		var err error
		if data, err = readRuntimeOverridesInput(path); err != nil {
			return nil, fmt.Errorf("read %s: %w", flagName, err)
		}
	case source.inlineGiven:
		if strings.TrimSpace(source.inline) == "" {
			return nil, fmt.Errorf("--runtime-overrides is empty; give a JSON object ({} for no overrides) or omit the flag")
		}
		if len(source.inline) > maxRuntimeOverridesBytes {
			return nil, fmt.Errorf("--runtime-overrides exceeds %d bytes", maxRuntimeOverridesBytes)
		}
		data = []byte(source.inline)
	default:
		return nil, nil
	}
	overrides, err := parseRuntimeOverridesJSONWithOptions(data, source.allowUnknown)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", flagName, err)
	}
	return overrides, nil
}

// readRuntimeOverridesInput reads an overrides file, or standard input for
// -, up to maxRuntimeOverridesBytes.
func readRuntimeOverridesInput(path string) ([]byte, error) {
	var reader io.Reader
	if path == "-" {
		reader = runtimeOverridesStdin
	} else {
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		reader = file
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxRuntimeOverridesBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxRuntimeOverridesBytes {
		return nil, fmt.Errorf("the runtime overrides exceed %d bytes", maxRuntimeOverridesBytes)
	}
	return data, nil
}

// parseRuntimeOverridesJSON is parseRuntimeOverridesJSONWithOptions refusing
// fields this apexctl does not know.
func parseRuntimeOverridesJSON(data []byte) (*cliRuntimeOverrides, error) {
	return parseRuntimeOverridesJSONWithOptions(data, false)
}

// parseRuntimeOverridesJSONWithOptions decodes a runtime settings override
// object and refuses what the controller would refuse for a new run. A field
// this apexctl does not know is refused, with every such path listed, before
// anything is uploaded: a controller that does not know it either refuses the
// create (400 naming the path) or, before it checked keys, ignores it and
// starts the run without it. allowUnknown keeps them (for a newer controller)
// and records them for a warning.
func parseRuntimeOverridesJSONWithOptions(data []byte, allowUnknown bool) (*cliRuntimeOverrides, error) {
	if bytes.HasPrefix(data, []byte{0xFF, 0xFE}) || bytes.HasPrefix(data, []byte{0xFE, 0xFF}) {
		return nil, fmt.Errorf("the runtime overrides are UTF-16 encoded; save them as UTF-8")
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("runtime overrides must be a JSON object")
	}
	var parsed cliRuntimeSettingsOverride
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	if err := decoder.Decode(&parsed); err != nil {
		return nil, cliRuntimeOverridesDecodeError(err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("runtime overrides must be a single JSON object")
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, trimmed); err != nil {
		return nil, cliRuntimeOverridesDecodeError(err)
	}
	overrides := &cliRuntimeOverrides{raw: json.RawMessage(compacted.Bytes()), parsed: parsed}

	for _, field := range parsed.OverrideFields {
		if strings.TrimSpace(field) == "" {
			return nil, fmt.Errorf("override_fields cannot contain empty field paths")
		}
	}
	// The controller owns the APEX_RUNTIME_OVERRIDE_* secret names it gives
	// credentials typed into runtime settings; naming one would point this
	// run at another run's credential. Both the decoded settings (what the
	// controller inspects) and the JSON as written (unknown fields included)
	// are checked.
	reEncoded, err := json.Marshal(parsed)
	if err != nil {
		return nil, fmt.Errorf("inspect runtime secret references: %w", err)
	}
	if reservedRuntimeOverrideSecretReference(reEncoded) || reservedRuntimeOverrideSecretReference(trimmed) {
		return nil, fmt.Errorf("runtime overrides cannot name reserved internal secret references; use a configured project secret with a non-reserved name")
	}
	var document map[string]any
	if err := json.Unmarshal(trimmed, &document); err != nil {
		return nil, cliRuntimeOverridesDecodeError(err)
	}
	if unknown := cliUnknownRuntimeOverrideFields(document); len(unknown) > 0 {
		if !allowUnknown {
			return nil, fmt.Errorf("runtime overrides have fields this apexctl does not know: %s; check their spelling, or pass --allow-unknown-runtime-overrides to send them to a newer controller", strings.Join(unknown, ", "))
		}
		overrides.unknownFields = unknown
	}
	overrides.unvaluedFields = cliUnvaluedOverrideFields(&parsed, document)
	// A listed env key with no value is refused, as the controller refuses it
	// on every write: {{env.KEY}} has no fallback, so the run would send an
	// empty string. An explicit "" still clears it.
	for _, field := range overrides.unvaluedFields {
		if key, ok := strings.CutPrefix(field, "env."); ok {
			return nil, fmt.Errorf("override_fields lists %s but the runtime overrides give env no %q entry; give the value (an empty string clears it)", field, key)
		}
	}
	credentials, err := runtimeOverrideCredentials(&parsed)
	if err != nil {
		return nil, err
	}
	overrides.credentials = credentials
	return overrides, nil
}

// cliRuntimeOverridesDecodeError words a JSON decode error by the field path
// and the JSON kinds, without the Go types of this copy of the controller's
// settings. Other errors (a dsl type's own message) are returned as they are.
func cliRuntimeOverridesDecodeError(err error) error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		field := strings.TrimSpace(typeErr.Field)
		if field == "" {
			field = "the value"
		}
		return fmt.Errorf("%s must be %s (got %s)", field, cliJSONKindName(typeErr.Type), typeErr.Value)
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return fmt.Errorf("not valid JSON at byte %d: %s", syntaxErr.Offset, strings.TrimPrefix(syntaxErr.Error(), "json: "))
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("not valid JSON: the object is incomplete")
	}
	return err
}

// cliJSONKindName names the JSON kind a Go type is decoded from.
func cliJSONKindName(t reflect.Type) string {
	if t == nil {
		return "another kind of value"
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Bool:
		return "true or false"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "a whole number"
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "a whole number of zero or more"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.String:
		return "a string"
	case reflect.Slice, reflect.Array:
		return "a list"
	case reflect.Map, reflect.Struct:
		return "an object"
	}
	return "another kind of value"
}

var (
	cliJSONUnmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
	cliTextUnmarshalerType = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()
)

// cliUnknownRuntimeOverrideFields lists, sorted, the paths of the object's
// fields that cliRuntimeSettingsOverride does not define, at any depth
// (http.request_timeout, think_time.typ). Keys match a field's JSON name as
// encoding/json matches them (case-insensitively); map keys are free, and a
// type that decodes itself is not looked into.
func cliUnknownRuntimeOverrideFields(document map[string]any) []string {
	var unknown []string
	cliCollectUnknownJSONFields(reflect.TypeOf(cliRuntimeSettingsOverride{}), document, "", &unknown)
	sort.Strings(unknown)
	return unknown
}

func cliCollectUnknownJSONFields(t reflect.Type, value any, path string, unknown *[]string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() == reflect.Interface || reflect.PointerTo(t).Implements(cliJSONUnmarshalerType) || reflect.PointerTo(t).Implements(cliTextUnmarshalerType) {
		return
	}
	join := func(key string) string {
		if path == "" {
			return key
		}
		return path + "." + key
	}
	switch t.Kind() {
	case reflect.Struct:
		object, ok := value.(map[string]any)
		if !ok {
			return
		}
		for key, child := range object {
			field, ok := cliJSONStructField(t, key)
			if !ok {
				*unknown = append(*unknown, join(key))
				continue
			}
			cliCollectUnknownJSONFields(field.Type, child, join(key), unknown)
		}
	case reflect.Map:
		object, ok := value.(map[string]any)
		if !ok {
			return
		}
		for key, child := range object {
			cliCollectUnknownJSONFields(t.Elem(), child, join(key), unknown)
		}
	case reflect.Slice, reflect.Array:
		list, ok := value.([]any)
		if !ok {
			return
		}
		for index, child := range list {
			cliCollectUnknownJSONFields(t.Elem(), child, join(strconv.Itoa(index)), unknown)
		}
	}
}

// cliJSONStructField finds the field encoding/json decodes key into: an exact
// JSON name first, then one equal under case folding, looking into embedded
// structs without a JSON name as encoding/json does.
func cliJSONStructField(t reflect.Type, key string) (reflect.StructField, bool) {
	var folded *reflect.StructField
	var visit func(reflect.Type) (reflect.StructField, bool)
	visit = func(structType reflect.Type) (reflect.StructField, bool) {
		for index := 0; index < structType.NumField(); index++ {
			field := structType.Field(index)
			tag := field.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if field.Anonymous && name == "" {
				embedded := field.Type
				for embedded.Kind() == reflect.Pointer {
					embedded = embedded.Elem()
				}
				if embedded.Kind() == reflect.Struct {
					if found, ok := visit(embedded); ok {
						return found, true
					}
					continue
				}
			}
			if field.PkgPath != "" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			if name == key {
				return field, true
			}
			if folded == nil && strings.EqualFold(name, key) {
				match := field
				folded = &match
			}
		}
		return reflect.StructField{}, false
	}
	if found, ok := visit(t); ok {
		return found, true
	}
	if folded != nil {
		return *folded, true
	}
	return reflect.StructField{}, false
}

// cliUnvaluedOverrideFields lists the override_fields entries the object
// gives no value at or under. The controller copies such an absence into the
// run (applyConfigOverrideField), clearing the script's value; that is how a
// field is cleared, so it is reported, not refused, except a listed env key,
// which parseRuntimeOverridesJSON refuses. A listed whole env with no env
// entries applies nothing and is not listed.
// runEvidenceRedaction reports the config.log.redact_run_evidence the
// overrides give the run, and whether they set it at all, as the controller
// applies the row: a listed log.redact_run_evidence copies exactly what the
// row holds (no value clears it), while a whole log section (a v1 row's, or
// a listed log) keeps the script's value unless the section sets one.
func (o *cliRuntimeOverrides) runEvidenceRedaction() (*bool, bool) {
	if o == nil {
		return nil, false
	}
	row := o.parsed
	var given *bool
	if row.Log != nil && row.Log.RedactRunEvidence != nil {
		value := *row.Log.RedactRunEvidence
		given = &value
	}
	if len(row.OverrideFields) == 0 {
		return given, given != nil
	}
	wholeSection := false
	for _, raw := range row.OverrideFields {
		switch cliCanonicalOverrideField(raw) {
		case "log.redact_run_evidence":
			return given, true
		case "log":
			wholeSection = true
		}
	}
	return given, wholeSection && given != nil
}

// unvaluedOverrideFieldWarning is runTest's warning for a listed field the
// overrides give no value. The run clears such a field, except
// websocket.reconnect, which the controller reads as reconnect turned off
// (rows stored when it was a plain boolean mean Disabled that way).
func unvaluedOverrideFieldWarning(field string) string {
	if field == "websocket.reconnect" {
		return "warning: override_fields lists websocket.reconnect, which the runtime overrides give no value; the run turns WebSocket reconnect off instead of keeping the script's value (give true or false to choose)"
	}
	return fmt.Sprintf("warning: override_fields lists %s, which the runtime overrides give no value; the run clears it instead of keeping the script's value", field)
}

func cliUnvaluedOverrideFields(o *cliRuntimeSettingsOverride, document map[string]any) []string {
	if o == nil || len(o.OverrideFields) == 0 {
		return nil
	}
	var given []string
	var walk func(path string, node any)
	walk = func(path string, node any) {
		given = append(given, cliCanonicalOverrideField(path))
		if object, ok := node.(map[string]any); ok {
			for key, child := range object {
				walk(path+"."+key, child)
			}
		}
	}
	for key, value := range document {
		if key != "override_fields" {
			walk(key, value)
		}
	}
	var unvalued []string
	for _, raw := range o.OverrideFields {
		field := cliCanonicalOverrideField(raw)
		if field == "env" || slices.Contains(unvalued, field) {
			continue
		}
		valued := false
		for _, path := range given {
			if path == field || (!cliOverrideFieldIsMapKey(field) && strings.HasPrefix(path, field+".")) {
				valued = true
				break
			}
		}
		if !valued {
			unvalued = append(unvalued, field)
		}
	}
	return unvalued
}

func reservedRuntimeOverrideSecretReference(payload []byte) bool {
	for _, match := range cliRuntimeOverrideSecretReferencePattern.FindAllSubmatch(payload, -1) {
		if len(match) < 2 {
			continue
		}
		name, err := engine.NormalizeLogicalSecretName(string(match[1]))
		if err == nil && strings.HasPrefix(name, runtimeOverrideReservedSecretPrefix) {
			return true
		}
	}
	return false
}

// runtimeOverrideCredentials lists the credential values in the overrides,
// at the paths and by the sensitivity rules the controller uses to turn them
// into platform secrets for a new run (protectRuntimeOverrideSecretsWithOptions
// with sensitiveEnvKey, sensitiveEnvValue and maskURLSecrets in pkg/api). Each
// value is listed whole and by its secret parts (an Authorization token, a
// userinfo password, a signature or credential query value), so an echo of
// either is scrubbed. Every credential in the JSON is listed, also one outside
// override_fields the controller drops, since the JSON still reaches it.
//
// A run apexctl creates has no earlier credential for a [REDACTED] marker to
// keep, so the controller refuses one at a path it keeps; it is refused here
// first, before the script is uploaded. An exact {{secret.NAME}} reference
// names a secret and is not one.
func runtimeOverrideCredentials(o *cliRuntimeSettingsOverride) ([]string, error) {
	coverage := newCLIRuntimeOverrideCoverage(o)
	var values []string
	add := func(path, value string, sensitive bool) error {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" || !sensitive {
			return nil
		}
		if strings.EqualFold(trimmed, scrub.Redacted) {
			if !coverage.keeps(path) {
				return nil
			}
			return fmt.Errorf("runtime override %s is %s; a new run has no saved credential to keep, so enter the credential or leave it out", path, scrub.Redacted)
		}
		if cliRuntimeOverrideExactSecretPattern.MatchString(trimmed) {
			return nil
		}
		values = append(values, value)
		values = append(values, cliCredentialParts(trimmed)...)
		values = append(values, cliFreeTextCredentialParts(trimmed)...)
		return nil
	}
	type entry struct {
		path      string
		value     string
		sensitive bool
	}
	// identityPaths are the user-name fields. The controller seals one with
	// its password, but a short user name is identity, not a secret, and is
	// not scrubbed as a bare substring (engine.MinBareIdentityRedactionBytes):
	// "api" or "u" would otherwise garble every message apexctl prints.
	identityPaths := map[string]struct{}{
		"http.auth.username": {}, "http.proxy.username": {},
		"soap.ws_security.username_token.username": {},
		"browser.http_credentials.username":        {}, "browser.proxy.username": {},
		"kafka.sasl_username": {}, "jms.username": {}, "network.username": {},
	}
	var entries []entry
	for key, value := range o.Env {
		entries = append(entries, entry{"env." + key, value, cliEnvCarriesTypedCredential(key, value)})
	}
	entries = append(entries, entry{"base_url", o.BaseURL, cliRootURLCarriesTypedCredential(o.BaseURL)})
	if o.HTTP != nil {
		h := o.HTTP
		authActive := h.Auth.Type != "" || h.Auth.Password != "" || h.Auth.Token != ""
		entries = append(entries,
			entry{"http.auth.username", h.Auth.Username, authActive || cliSensitiveValue(h.Auth.Username)},
			entry{"http.auth.password", h.Auth.Password, true},
			entry{"http.auth.token", h.Auth.Token, true},
			entry{"http.proxy.url", h.Proxy.URL, cliRootURLCarriesTypedCredential(h.Proxy.URL)},
			entry{"http.proxy.pac_url", h.Proxy.PACURL, cliRootURLCarriesTypedCredential(h.Proxy.PACURL)},
			entry{"http.proxy.username", h.Proxy.Username, true},
			entry{"http.proxy.password", h.Proxy.Password, true},
		)
		for name, value := range h.DefaultHeaders {
			entries = append(entries, entry{"http.default_headers." + name, value, cliHeaderCarriesTypedCredential(name, value)})
		}
		for index, header := range h.DefaultHeaderList {
			entries = append(entries, entry{fmt.Sprintf("http.default_header_list.%d.%s", index, header.Name), header.Value, cliHeaderCarriesTypedCredential(header.Name, header.Value)})
		}
	}
	if o.SOAP != nil && o.SOAP.WSSecurity != nil && o.SOAP.WSSecurity.UsernameToken != nil {
		token := o.SOAP.WSSecurity.UsernameToken
		authActive := token.PasswordType != "" || token.Password != ""
		entries = append(entries,
			entry{"soap.ws_security.username_token.username", token.Username, authActive || cliSensitiveValue(token.Username)},
			entry{"soap.ws_security.username_token.password", token.Password, true},
		)
	}
	if o.BrowserConfig != nil {
		b := o.BrowserConfig
		credentialsActive := b.HTTPCredentials.Username != "" || b.HTTPCredentials.Password != ""
		entries = append(entries,
			entry{"browser.http_credentials.username", b.HTTPCredentials.Username, credentialsActive},
			entry{"browser.http_credentials.password", b.HTTPCredentials.Password, true},
			entry{"browser.proxy.server", b.Proxy.Server, cliRootURLCarriesTypedCredential(b.Proxy.Server)},
			entry{"browser.proxy.username", b.Proxy.Username, true},
			entry{"browser.proxy.password", b.Proxy.Password, true},
		)
		for index, certificate := range b.ClientCertificates {
			entries = append(entries, entry{fmt.Sprintf("browser.client_certificates.%d.passphrase", index), certificate.Passphrase, true})
		}
		entries = append(entries, entry{"browser.storage_state", b.StorageState, true})
		if session := b.Session; session != nil {
			for index, identity := range session.Identities {
				entries = append(entries,
					entry{fmt.Sprintf("browser.session.identities.%d.password", index), identity.Password, true},
					entry{fmt.Sprintf("browser.session.identities.%d.storage_state", index), identity.StorageState, true},
				)
			}
			if session.JWT != nil {
				entries = append(entries, entry{"browser.session.jwt.private_key", session.JWT.PrivateKey, true})
			}
		}
	}
	// Native protocol sections, by the controller's classes
	// (runtimeProtocolCredentialLeaves in pkg/api).
	freeText := func(prefix string, values map[string]string) {
		for key, value := range values {
			entries = append(entries, entry{prefix + "." + key, value, cliFreeTextSecretBearing(key, value)})
		}
	}
	if k := o.Kafka; k != nil {
		active := k.SASLMechanism != "" || k.SASLPassword != "" || k.SASLPasswordSecret != ""
		entries = append(entries,
			entry{"kafka.sasl_username", k.SASLUsername, active || cliSensitiveValue(k.SASLUsername)},
			entry{"kafka.sasl_password", k.SASLPassword, true},
			entry{"kafka.schema_registry_url", k.SchemaRegistryURL, cliRuntimeURLSecretBearing(k.SchemaRegistryURL)},
		)
		if k.OAuth != nil {
			entries = append(entries,
				entry{"kafka.oauth.client_secret", k.OAuth.ClientSecret, true},
				entry{"kafka.oauth.token_url", k.OAuth.TokenURL, cliRuntimeURLSecretBearing(k.OAuth.TokenURL)},
			)
		}
		for index, broker := range k.Brokers {
			entries = append(entries, entry{fmt.Sprintf("kafka.brokers.%d", index), broker, cliRuntimeURLSecretBearing(broker)})
		}
		freeText("kafka.properties", k.Properties)
	}
	if j := o.JMS; j != nil {
		entries = append(entries,
			entry{"jms.username", j.Username, j.Password != "" || cliSensitiveValue(j.Username)},
			entry{"jms.password", j.Password, true},
			entry{"jms.broker_url", j.BrokerURL, cliRuntimeURLSecretBearing(j.BrokerURL)},
		)
		freeText("jms.properties", j.Properties)
	}
	if e := o.EventHubs; e != nil {
		entries = append(entries,
			entry{"eventhubs.connection_string", e.ConnectionString, true},
			entry{"eventhubs.checkpoint_container_url", e.CheckpointContainerURL, cliRuntimeURLSecretBearing(e.CheckpointContainerURL)},
		)
	}
	if g := o.GRPC; g != nil {
		for name, value := range g.Metadata {
			// The controller's plan check: a credential metadata name (narrowed as
			// cliMetadataNameCarriesCredential) or value, unless a project reference.
			entries = append(entries, entry{"grpc.metadata." + name, value, (cliMetadataNameCarriesCredential(name) || cliSensitiveValue(value)) && cliHeaderCarriesTypedCredential(name, value)})
		}
	}
	if d := o.Database; d != nil {
		entries = append(entries, entry{"database.dsn", d.DSN, true})
	}
	if n := o.Network; n != nil {
		entries = append(entries,
			entry{"network.username", n.Username, n.Password != "" || cliSensitiveValue(n.Username)},
			entry{"network.password", n.Password, true},
			entry{"network.address", n.Address, cliRuntimeURLSecretBearing(n.Address)},
		)
	}
	if a := o.Appium; a != nil {
		entries = append(entries, entry{"appium.server_url", a.ServerURL, cliRuntimeURLSecretBearing(a.ServerURL)})
		entries = append(entries, entry{"appium.app.ref", a.App.Ref, cliRuntimeURLSecretBearing(a.App.Ref)})
		var walk func(path, key string, node any)
		walk = func(path, key string, node any) {
			switch typed := node.(type) {
			case string:
				entries = append(entries, entry{path, typed, cliFreeTextSecretBearing(key, typed) || (cliCredentialCapabilityKey(key) && !cliRuntimeOverrideExactSecretPattern.MatchString(strings.TrimSpace(typed)))})
			case map[string]any:
				for childKey, child := range typed {
					walk(path+"."+childKey, childKey, child)
				}
			case []any:
				for index, child := range typed {
					walk(fmt.Sprintf("%s.%d", path, index), key, child)
				}
			}
		}
		for key, value := range a.Capabilities {
			walk("appium.capabilities."+key, key, value)
		}
		for key, value := range a.Provider.Options {
			walk("appium.provider.options."+key, key, value)
		}
	}
	for _, item := range entries {
		if _, identity := identityPaths[item.path]; identity && len(strings.TrimSpace(item.value)) < engine.MinBareIdentityRedactionBytes && !cliSensitiveValue(item.value) {
			continue
		}
		if err := add(item.path, item.value, item.sensitive); err != nil {
			return nil, err
		}
	}
	return values, nil
}

// cliRuntimeOverrideCoverage answers which paths of the overrides the
// controller keeps. Without override_fields every section given replaces the
// script's whole section (v1), so every path is kept. With override_fields
// the controller keeps only the listed fields (mergeRuntimeSettingsPartial),
// plus the whole env map when env is given and no env field is listed
// (resolveEffectiveOverrideFields).
type cliRuntimeOverrideCoverage struct {
	partial bool
	fields  []string
}

func newCLIRuntimeOverrideCoverage(o *cliRuntimeSettingsOverride) cliRuntimeOverrideCoverage {
	if o == nil || len(o.OverrideFields) == 0 {
		return cliRuntimeOverrideCoverage{}
	}
	coverage := cliRuntimeOverrideCoverage{partial: true}
	hasEnv := false
	for _, raw := range o.OverrideFields {
		field := cliCanonicalOverrideField(raw)
		if field == "env" || strings.HasPrefix(field, "env.") {
			hasEnv = true
		}
		coverage.fields = append(coverage.fields, field)
	}
	if len(o.Env) > 0 && !hasEnv {
		coverage.fields = append(coverage.fields, "env")
	}
	return coverage
}

// keeps reports whether the controller keeps the value at path, a canonical
// override path such as env.KEY, base_url or http.auth.password.
func (c cliRuntimeOverrideCoverage) keeps(path string) bool {
	if !c.partial {
		return true
	}
	for _, field := range c.fields {
		if path == field || (strings.HasPrefix(path, field+".") && !cliOverrideFieldIsMapKey(field)) {
			return true
		}
	}
	return false
}

// cliOverrideFieldIsMapKey mirrors the controller's runtimeOverridePathIsMapKey
// for the map keys the CLI checks: an env or default header key may hold dots
// and covers only itself, never a longer key that starts with it.
func cliOverrideFieldIsMapKey(field string) bool {
	return strings.HasPrefix(field, "env.") ||
		strings.HasPrefix(field, "http.default_headers.") ||
		strings.HasPrefix(field, "transaction_sla.transactions.")
}

// lists reports whether override_fields names path itself (canonically),
// so the controller keeps it even when the overrides give it no value.
func (c cliRuntimeOverrideCoverage) lists(path string) bool {
	return c.partial && slices.Contains(c.fields, path)
}

// cliCanonicalOverrideField is the controller's normalizeOneRuntimeOverrideField
// for the paths the CLI checks: a config. prefix is dropped, the compact
// aliases map to their section paths, struct segments match case-insensitively
// (JSON tags are lower case), and env keys and default header names keep their
// case. A field the controller would refuse is returned as written; the
// controller reports it.
func cliCanonicalOverrideField(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(trimmed), "config.") {
		trimmed = strings.TrimSpace(trimmed[len("config."):])
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "iterations":
		return "run_logic.iterations"
	case "log_level":
		return "log.level"
	case "auto_transactions":
		return "run_logic.auto_transactions"
	case "browser_config":
		return "browser"
	}
	if strings.HasPrefix(lower, "browser_config.") {
		trimmed = "browser." + trimmed[len("browser_config."):]
		lower = strings.ToLower(trimmed)
	}
	if strings.HasPrefix(lower, "env.") {
		return "env." + strings.TrimSpace(trimmed[len("env."):])
	}
	// Struct segments are matched case-insensitively against the script
	// config's JSON tags; past a map-typed field (http.default_headers,
	// grpc.metadata, kafka.properties, appium.capabilities, ...) the rest is
	// the map key and keeps its case, as the controller keeps it.
	segments := strings.Split(trimmed, ".")
	current := reflect.TypeOf(dsl.ScriptConfig{})
	canonical := make([]string, 0, len(segments))
	for index, segment := range segments {
		segment = strings.ToLower(strings.TrimSpace(segment))
		canonical = append(canonical, segment)
		if current == nil {
			continue
		}
		for current.Kind() == reflect.Pointer {
			current = current.Elem()
		}
		field, ok := cliStructFieldByJSONTag(current, segment)
		if !ok {
			current = nil
			continue
		}
		current = field.Type
		for current.Kind() == reflect.Pointer {
			current = current.Elem()
		}
		if current.Kind() == reflect.Map && index < len(segments)-1 {
			return strings.Join(canonical, ".") + "." + strings.TrimSpace(strings.Join(segments[index+1:], "."))
		}
	}
	return strings.Join(canonical, ".")
}

// cliStructFieldByJSONTag finds a struct field by its JSON tag name.
func cliStructFieldByJSONTag(structType reflect.Type, tag string) (reflect.StructField, bool) {
	if structType.Kind() != reflect.Struct {
		return reflect.StructField{}, false
	}
	for index := 0; index < structType.NumField(); index++ {
		field := structType.Field(index)
		if field.PkgPath != "" {
			continue
		}
		if name, _, _ := strings.Cut(field.Tag.Get("json"), ","); name == tag {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

// cliLegacyDSNEnvMarkers are the database, cache and broker DSN names the
// controller treats as credentials whatever their value (legacySensitiveEnvKey).
var cliLegacyDSNEnvMarkers = []string{
	"database_url", "db_url", "jdbc_url", "redis_url", "cache_url",
	"broker_url", "amqp_url", "dsn", "connection_string",
}

// cliSensitiveEnvKey mirrors the controller's sensitiveEnvKey (including
// legacySensitiveEnvKey's DSN class).
func cliSensitiveEnvKey(key string) bool {
	if scrub.SensitiveName(key) || credential.SensitiveEnvName(key) || credential.RuntimeCredentialEnvName(key) {
		return true
	}
	normalized := strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(strings.ToLower(strings.TrimSpace(key)))
	for _, marker := range cliLegacyDSNEnvMarkers {
		if normalized == marker || strings.HasSuffix(normalized, "_"+marker) {
			return true
		}
	}
	return false
}

// cliSensitiveValue mirrors the controller's sensitiveEnvValue, which it
// applies to env values, default header values and a SOAP username.
func cliSensitiveValue(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "bearer ") || strings.HasPrefix(lower, "basic ") || strings.HasPrefix(lower, "apikey ") ||
		strings.Contains(lower, "sharedaccesskey=") || strings.Contains(lower, "accountkey=") || strings.Contains(lower, "sig=") {
		return true
	}
	if (strings.HasPrefix(trimmed, "AKIA") || strings.HasPrefix(trimmed, "ASIA")) && len(trimmed) >= 16 {
		return true
	}
	if scrub.Value(trimmed, scrub.Policy{}) != trimmed {
		return true
	}
	if cliHasURLUserinfo(trimmed) {
		return true
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	for key, values := range parsed.Query() {
		if !cliSensitiveQueryKey(key) {
			continue
		}
		for _, candidate := range values {
			if strings.TrimSpace(candidate) != "" {
				return true
			}
		}
	}
	return false
}

// cliFreeTextSecretBearing mirrors the controller's runtimeFreeTextSecretBearing
// for a property or capability value: one exact {{secret.NAME}} reference is
// secret only under a credential key; text combining references with other
// text is secret only when it carries literal credential material; any other
// value is secret by its key, its shape, or the credential material it carries
// (a JAAS password="...", URL userinfo, a SharedAccessKey= pair).
func cliFreeTextSecretBearing(key, value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	sensitiveKey := cliSettingNameCarriesCredential(key, cliSensitiveEnvKey)
	if cliRuntimeOverrideExactSecretPattern.MatchString(trimmed) {
		return sensitiveKey
	}
	carries := len(cliFreeTextCredentialParts(trimmed)) > 0
	if cliRuntimeOverrideSecretReferencePattern.MatchString(value) {
		return carries
	}
	return sensitiveKey || cliSensitiveValue(value) || carries
}

// cliBareSessionAuthNameParts, cliSettingNameCarriesCredential and
// cliMetadataNameCarriesCredential mirror the controller's
// bareSessionAuthNameParts, runtimeSettingNameCarriesCredential and
// runtimeMetadataNameCarriesCredential: in a property key or metadata name
// the bare session and auth words name a setting (session_id,
// x-session-affinity), not a credential, unless a credential noun follows.
var cliBareSessionAuthNameParts = map[string]struct{}{
	"session": {}, "sessionid": {}, "sid": {}, "auth": {}, "authentication": {},
}

func cliSettingNameCarriesCredential(name string, rule func(string) bool) bool {
	if credential.NonCredentialName(name) || !rule(name) {
		return false
	}
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r))
	})
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if _, bare := cliBareSessionAuthNameParts[credential.NormalizeName(part)]; !bare {
			kept = append(kept, part)
		}
	}
	if len(kept) == len(parts) {
		return true
	}
	return len(kept) > 0 && rule(strings.Join(kept, "_"))
}

func cliMetadataNameCarriesCredential(name string) bool {
	return credential.ListedSensitiveHeader(name) || cliSettingNameCarriesCredential(name, scrub.Policy{}.SensitiveHeader)
}

// cliCredentialCapabilityTails and cliCredentialCapabilityKey mirror the
// controller's credentialCapabilityKey: an Appium capability whose final
// dotted or colon segment (or that segment's last _/- part) names a
// device-cloud credential, as browserstack.key or testobject_api_key.
var cliCredentialCapabilityTails = map[string]bool{
	"key": true, "accesskey": true, "apikey": true, "token": true, "accesstoken": true,
	"authtoken": true, "secret": true, "password": true, "passwd": true, "pwd": true,
	"unlockkey": true, "passcodekey": true, "llmapikey": true,
}

func cliCredentialCapabilityKey(key string) bool {
	name := strings.ToLower(strings.TrimSpace(key))
	if index := strings.LastIndexAny(name, ".:"); index >= 0 {
		name = name[index+1:]
	}
	if cliCredentialCapabilityTails[name] {
		return true
	}
	if index := strings.LastIndexAny(name, "_-"); index >= 0 {
		return cliCredentialCapabilityTails[name[index+1:]]
	}
	return false
}

// cliFreeTextAssignment is the controller's importSettingCredentialAssignment:
// name=value pairs inside free text (JAAS options, connection strings, DSN
// keywords), quoted or not.
var cliFreeTextAssignment = regexp.MustCompile(`([A-Za-z0-9_.\-]+)\s*=\s*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|([^\s;,&"']+))`)

// cliFreeTextURLScheme locates a URL scheme separator anywhere in a token.
var cliFreeTextURLScheme = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://`)

// cliFreeTextCredentialParts lists the literal credential material in free
// text, by the controller's importSettingTextCredentialFragments rule: a
// literal userinfo password (or lone userinfo part after a scheme) in any
// token, and the value of a credential-named or sig assignment. A
// {{secret.NAME}} reference is never material.
func cliFreeTextCredentialParts(text string) []string {
	var parts []string
	material := func(part string) bool {
		part = strings.TrimSpace(part)
		return part != "" && !cliRuntimeOverrideExactSecretPattern.MatchString(part)
	}
	for _, raw := range strings.Fields(text) {
		token := strings.Trim(raw, `"'(),;[]{}`)
		schemes := cliFreeTextURLScheme.FindAllStringIndex(token, -1)
		if len(schemes) == 0 {
			if strings.HasPrefix(strings.ToLower(token), "mailto:") {
				continue
			}
			if _, password, hasPassword, ok := cliAuthorityUserinfo(token); ok && hasPassword && material(password) {
				parts = append(parts, password)
			}
			continue
		}
		for _, loc := range schemes {
			user, password, hasPassword, ok := cliAuthorityUserinfo(token[loc[1]:])
			if !ok {
				continue
			}
			if hasPassword && material(password) {
				parts = append(parts, password)
			} else if !hasPassword && material(user) {
				parts = append(parts, user)
			}
		}
	}
	pair := func(name, value string) bool {
		if !material(value) {
			return false
		}
		value = strings.TrimSpace(value)
		return strings.EqualFold(name, "sig") && credential.MatchableNamedValue(name, value) ||
			credential.SensitiveName(name) && !credential.NonCredentialName(name) && credential.MatchableNamedValue(name, value)
	}
	for _, match := range cliFreeTextAssignment.FindAllStringSubmatch(text, -1) {
		name, value := match[1], strings.TrimSpace(match[2]+match[3]+match[4])
		if pair(name, value) {
			parts = append(parts, value)
		}
	}
	// The controller's importSettingNestedCredentialPairs: the name=value
	// pairs an unquoted assignment value would otherwise swallow
	// (next=https://h/c?token=..., a=b?sig=...). The text is split at
	// whitespace, quotes and the query, fragment and parameter delimiters,
	// and every '=' in a segment starts a pair.
	segments := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '?', '#', '&', ';', ',', '"', '\'', ' ', '\t', '\n', '\r', '\v', '\f':
			return true
		}
		return false
	})
	for _, segment := range segments {
		for i := 0; i < len(segment); i++ {
			if segment[i] != '=' {
				continue
			}
			nameStart := i
			for nameStart > 0 && cliFreeTextNameByte(segment[nameStart-1]) {
				nameStart--
			}
			name := segment[nameStart:i]
			if name == "" || !strings.EqualFold(name, "sig") && !credential.SensitiveName(name) {
				continue
			}
			if value := cliTrimFreeTextToken(segment[i+1:]); pair(name, value) {
				parts = append(parts, value)
			}
		}
	}
	return parts
}

func cliFreeTextNameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_' || b == '.' || b == '-'
}

// cliTrimFreeTextToken is the controller's importSettingTrimToken: quotes and
// punctuation, then unbalanced braces, are trimmed from the token's ends.
func cliTrimFreeTextToken(token string) string {
	token = strings.Trim(token, `"'(),;[]`)
	open, closing := strings.Count(token, "{"), strings.Count(token, "}")
	for closing > open && strings.HasSuffix(token, "}") {
		token = token[:len(token)-1]
		closing--
	}
	for open > closing && strings.HasPrefix(token, "{") {
		token = token[1:]
		open--
	}
	return strings.Trim(token, `"'(),;[]`)
}

// cliAuthorityUserinfo is the controller's importSettingAuthorityUserinfo:
// the userinfo of the authority that starts rest, which ends at the first
// '/', '?' or '#'; userinfo is everything before its last '@'.
func cliAuthorityUserinfo(rest string) (user, password string, hasPassword, ok bool) {
	authority := rest
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	at := strings.LastIndex(authority, "@")
	if at <= 0 {
		return "", "", false, false
	}
	user, password, hasPassword = strings.Cut(authority[:at], ":")
	return user, password, hasPassword, true
}

// cliSchemedValuePattern is the controller's executionPlanSchemedValuePattern.
var cliSchemedValuePattern = regexp.MustCompile(`(?i)^(bearer|basic|apikey|token|digest|negotiate|ntlm)\s+(.+)$`)

// cliAuthorityPattern is the controller's executionPlanAuthorityPattern.
var cliAuthorityPattern = regexp.MustCompile(`(?i)^(?:[a-z][a-z0-9+.-]*://)?([^/?#\s]*)@[^/?#\s]`)

// cliReferenceParamPattern is the controller's executionPlanReferenceParamPattern.
var cliReferenceParamPattern = regexp.MustCompile(`[?&#;][^=&#;?]*=\{\{\s*secret\.[^}]*\}\}`)

// cliAnySecretPattern is the controller's runtimeOverrideAnySecretPattern.
var cliAnySecretPattern = regexp.MustCompile(`\{\{\s*secret\.`)

// cliProjectSecretReference is the controller's
// isExecutionPlanSecretReference: one exact reference that is not a
// controller-reserved APEX_RUNTIME_OVERRIDE_* name.
func cliProjectSecretReference(value string) bool {
	match := cliRuntimeOverrideExactSecretPattern.FindStringSubmatch(strings.TrimSpace(value))
	if len(match) != 3 {
		return false
	}
	name, err := engine.NormalizeLogicalSecretName(match[1])
	return err == nil && !strings.HasPrefix(name, runtimeOverrideReservedSecretPrefix)
}

// cliSchemedProjectSecretReference is the controller's
// isExecutionPlanSchemedSecretReference: one exact project reference, or an
// Authorization scheme followed by one.
func cliSchemedProjectSecretReference(value string) bool {
	if cliProjectSecretReference(value) {
		return true
	}
	match := cliSchemedValuePattern.FindStringSubmatch(strings.TrimSpace(value))
	return len(match) == 3 && cliProjectSecretReference(match[2])
}

// cliCookieOfReferences is the controller's executionPlanCookieOfReferences.
func cliCookieOfReferences(value string) bool {
	parts := strings.Split(value, ";")
	pairs := 0
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		separator := strings.IndexByte(part, '=')
		if separator <= 0 || strings.TrimSpace(part[:separator]) == "" || !cliProjectSecretReference(part[separator+1:]) {
			return false
		}
		pairs++
	}
	return pairs > 0
}

// cliHeaderCarriesTypedCredential mirrors the controller's
// runtimeHeaderCarriesTypedCredential: a header or gRPC metadata value holding
// credential material other than project references.
func cliHeaderCarriesTypedCredential(name, value string) bool {
	if strings.TrimSpace(value) == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(name), "Cookie") {
		return !cliProjectSecretReference(value) && !cliCookieOfReferences(value)
	}
	if (scrub.Policy{}).SensitiveHeader(name) || cliSensitiveValue(value) {
		return !cliSchemedProjectSecretReference(value)
	}
	return false
}

// cliEnvCarriesTypedCredential mirrors the controller's
// runtimeEnvCarriesTypedCredential under sensitiveEnvKey.
func cliEnvCarriesTypedCredential(key, value string) bool {
	if strings.TrimSpace(value) == "" || cliSchemedProjectSecretReference(value) {
		return false
	}
	return cliSensitiveEnvKey(key) || cliSensitiveValue(value)
}

// cliURLWithoutReferenceParams is the controller's urlWithoutReferenceParams.
func cliURLWithoutReferenceParams(rest string) string {
	var neutral strings.Builder
	last := 0
	for _, match := range cliReferenceParamPattern.FindAllStringIndex(rest, -1) {
		start, end := match[0], match[1]
		if end < len(rest) && !strings.ContainsRune("&;#", rune(rest[end])) {
			continue
		}
		pair := rest[start:end]
		separator := strings.IndexByte(pair, '=')
		if separator < 0 || !cliProjectSecretReference(pair[separator+1:]) {
			continue
		}
		neutral.WriteString(rest[last:start])
		neutral.WriteString(pair[:1])
		last = end
	}
	neutral.WriteString(rest[last:])
	return neutral.String()
}

// cliURLCarriesTypedCredential is the controller's
// executionPlanURLCarriesTypedCredential: userinfo or credential query or
// fragment values that are not each one exact project reference.
func cliURLCarriesTypedCredential(raw string) bool {
	value := strings.TrimSpace(raw)
	if value == "" {
		return false
	}
	rest := value
	if match := cliAuthorityPattern.FindStringSubmatchIndex(value); match != nil {
		for _, part := range strings.Split(value[match[2]:match[3]], ":") {
			decoded := part
			if unescaped, err := url.PathUnescape(part); err == nil {
				decoded = unescaped
			}
			if part != "" && !cliProjectSecretReference(decoded) {
				return true
			}
		}
		rest = value[:match[2]] + value[match[3]+1:]
	}
	return cliSensitiveURL(cliURLWithoutReferenceParams(rest))
}

// cliRootURLCarriesTypedCredential mirrors the controller's
// runtimeRootURLCarriesTypedCredential for base_url, http.proxy.url and the
// browser proxy server.
func cliRootURLCarriesTypedCredential(value string) bool {
	return cliSensitiveURL(value) && cliURLCarriesTypedCredential(value)
}

// cliRuntimeURLSecretBearing mirrors the controller's runtimeURLSecretBearing
// for the native protocol URL leaves: a URL the URL masker changes is secret
// when its credential parts are not all project references; otherwise a
// signature (sig=) or other credential shape outside the reference pairs is.
func cliRuntimeURLSecretBearing(value string) bool {
	if cliSensitiveURL(value) {
		return cliURLCarriesTypedCredential(value)
	}
	if cliAnySecretPattern.MatchString(value) {
		literal := cliRuntimeOverrideSecretReferencePattern.ReplaceAllString(cliURLWithoutReferenceParams(value), "")
		literal = cliAnySecretPattern.ReplaceAllString(literal, "")
		return cliSensitiveValue(literal)
	}
	return cliSensitiveValue(value)
}

// cliSensitiveURL mirrors the controller's maskURLSecrets(raw) != raw for
// base_url and proxy URLs: userinfo (also scheme-less user:password@host) or
// a credential-shaped query or fragment value, a signature (sig=) included.
func cliSensitiveURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if cliHasURLUserinfo(trimmed) {
		return true
	}
	return scrub.ValueURLWithNames(raw, cliSensitiveQueryKey) != raw
}

// cliHasURLUserinfo is the controller's maskURLUserinfo(raw) != raw.
func cliHasURLUserinfo(trimmed string) bool {
	parsed, err := url.Parse(trimmed)
	if err == nil && parsed.User != nil {
		return true
	}
	return cliHasSchemeLessURLUserinfo(trimmed)
}

// cliHasSchemeLessURLUserinfo mirrors the controller's
// hasSchemeLessURLUserinfo: the credential shape user:password@host, which
// net/url parses as a path.
func cliHasSchemeLessURLUserinfo(raw string) bool {
	at := strings.LastIndex(raw, "@")
	if at <= 0 || at == len(raw)-1 {
		return false
	}
	colon := strings.Index(raw[:at], ":")
	if colon <= 0 || colon >= at-1 {
		return false
	}
	switch strings.ToLower(raw[:colon]) {
	case "mailto", "tel", "urn", "data":
		return false
	}
	if strings.HasPrefix(raw[colon+1:], "//") {
		return false
	}
	if strings.ContainsAny(raw[:at], "/?# \t\r\n") {
		return false
	}
	parsed, err := url.Parse("//" + raw)
	return err == nil && parsed.User != nil && parsed.User.Username() != "" && parsed.Hostname() != ""
}

func cliSensitiveQueryKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	return scrub.SensitiveName(key) || normalized == "sig" || strings.HasSuffix(normalized, "signature")
}

// cliCredentialParts lists the secret parts of a credential value that can be
// printed on their own: an Authorization-style token, a userinfo password,
// credential query values, and the key values of a connection string.
func cliCredentialParts(trimmed string) []string {
	var parts []string
	addPart := func(part string) {
		if part = strings.TrimSpace(part); part != "" && part != trimmed {
			parts = append(parts, part)
		}
	}
	if scheme, token, ok := strings.Cut(trimmed, " "); ok && cliAuthorizationScheme(scheme) {
		addPart(token)
	}
	userinfoURL, err := url.Parse(trimmed)
	if (err != nil || userinfoURL.User == nil) && cliHasSchemeLessURLUserinfo(trimmed) {
		userinfoURL, err = url.Parse("//" + trimmed)
	}
	if err == nil && userinfoURL.User != nil {
		if password, ok := userinfoURL.User.Password(); ok {
			addPart(password)
			if escaped := userinfoURL.User.String(); strings.Contains(escaped, ":") {
				_, rawPassword, _ := strings.Cut(escaped, ":")
				addPart(rawPassword)
			}
		}
	}
	if parsed, err := url.Parse(trimmed); err == nil {
		for _, rawQuery := range []string{parsed.RawQuery, parsed.Fragment} {
			for _, pair := range strings.Split(rawQuery, "&") {
				key, value, ok := strings.Cut(pair, "=")
				if !ok || !cliSensitiveQueryKey(key) {
					continue
				}
				addPart(value)
				if decoded, err := url.QueryUnescape(value); err == nil {
					addPart(decoded)
				}
			}
		}
	}
	// Connection strings: Key=value pairs separated by ';' (or '&').
	for _, pair := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == ';' || r == '&' }) {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		normalized := strings.ToLower(strings.TrimSpace(key))
		if normalized == "sharedaccesskey" || normalized == "accountkey" || normalized == "sig" || scrub.SensitiveName(key) {
			addPart(value)
		}
	}
	return parts
}

func cliAuthorizationScheme(scheme string) bool {
	switch strings.ToLower(scheme) {
	case "bearer", "basic", "apikey":
		return true
	}
	return false
}

// validateRuntimeOverridesWithFlags checks the overrides against the other
// run flags. Runtime overrides are applied by the controller to the run it
// creates, so they need --api. --env and --base-url keep their meaning (they
// are applied to the script before it is uploaded) and combine with the
// overrides; a key or base URL set to different values in both places is
// refused rather than one silently winning.
func validateRuntimeOverridesWithFlags(overrides *cliRuntimeOverrides, args runArgs) error {
	if overrides == nil {
		return nil
	}
	if strings.TrimSpace(args.api) == "" {
		return fmt.Errorf("--runtime-overrides requires --api: the controller applies runtime overrides to the run it creates; a local run takes --env and --base-url")
	}
	// Only what the controller keeps can conflict: with override_fields, an
	// unlisted base_url or env key is dropped (env given without any env
	// field is kept whole). A base_url or env.KEY listed by name is kept even
	// with no value: the controller copies the empty value into the run
	// (applyRuntimeOverridesPartial), so it conflicts with a flag that sets one.
	coverage := newCLIRuntimeOverrideCoverage(&overrides.parsed)
	baseURLKept := (overrides.parsed.BaseURL != "" && coverage.keeps("base_url")) || coverage.lists("base_url")
	if args.baseURL != "" && baseURLKept && strings.TrimSpace(args.baseURL) != strings.TrimSpace(overrides.parsed.BaseURL) {
		return fmt.Errorf("--base-url and base_url in the runtime overrides differ; set the base URL in one place")
	}
	for key, value := range args.env {
		override, ok := overrides.parsed.Env[key]
		if !ok && coverage.lists("env."+key) {
			override, ok = "", true
		}
		if ok && coverage.keeps("env."+key) && override != value {
			return fmt.Errorf("--env %s and env.%s in the runtime overrides differ; set it in one place", key, key)
		}
	}
	return nil
}

// runtimeOverrideServiceAccountWarning warns, when apexctl authenticates with
// an API key (a service account on the controller) and the overrides carry a
// credential literal, that the controller refuses to create platform secrets
// for a service account, so the create fails after the script upload (the
// uploaded script is then deleted). It is a warning, not a refusal: in an
// auth-bypass development controller a key may not resolve to a service account.
// A bearer token can belong to a person, so it is not warned about.
func runtimeOverrideServiceAccountWarning(args runArgs) string {
	if args.runtimeOverrides == nil || len(args.runtimeOverrides.credentials) == 0 || strings.TrimSpace(args.apiKey) == "" {
		return ""
	}
	return "warning: the runtime overrides carry credentials, and an API key signs in as a service account; the controller refuses to make platform secrets from a service account's credentials, so reference project secrets with {{secret.NAME}} instead"
}

// withRuntimeOverrideCredentialRedaction keeps the overrides' credentials out
// of CLI output. They become platform secrets on the controller, so they are
// registered as platform-managed values, not script-sourced ones. A
// credential that cannot be registered (the redaction value limits) is an
// error: apexctl would otherwise print it.
func withRuntimeOverrideCredentialRedaction(rc *engine.RedactionConfig, overrides *cliRuntimeOverrides) (*engine.RedactionConfig, error) {
	if overrides == nil || len(overrides.credentials) == 0 {
		return rc, nil
	}
	withCredentials, err := engine.WithSecretValueRedactionChecked(rc, overrides.credentials)
	if err != nil {
		return nil, fmt.Errorf("the runtime overrides' credentials cannot be kept out of apexctl output: %w; reference project secrets with {{secret.NAME}} instead", err)
	}
	return withCredentials, nil
}

// runtimeOverridesNeedPartialContract reports overrides the controller must
// apply field by field: a non-empty override_fields list.
func runtimeOverridesNeedPartialContract(settings json.RawMessage) bool {
	var sent struct {
		OverrideFields []string `json:"override_fields"`
	}
	return json.Unmarshal(settings, &sent) == nil && len(sent.OverrideFields) > 0
}

// cliRuntimeOverrideSectionAliases are the sections a controller may report
// a given top-level key under (a legacy alias and its section).
var cliRuntimeOverrideSectionAliases = map[string][]string{
	"iterations":        {"run_logic"},
	"auto_transactions": {"run_logic"},
	"log_level":         {"log"},
	"browser":           {"browser_config"},
	"browser_config":    {"browser"},
}

// runtimeOverridesEchoProblem checks the runtime_settings a create-test
// response reports against the overrides sent, by presence only: values come
// back masked, sealed or canonicalized. With override_fields the response
// must carry override_fields (a controller without it applies every section
// given whole, and refuses a listed field it does not know). Without them,
// every section apexctl knows and gave a value must come back (a controller
// without a section drops it). It returns "" when the response confirms the
// overrides.
func runtimeOverridesEchoProblem(settings json.RawMessage, echoed map[string]json.RawMessage) string {
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(settings, &sent); err != nil {
		return ""
	}
	if runtimeOverridesNeedPartialContract(settings) {
		var fields []string
		if raw, ok := echoed["override_fields"]; ok {
			_ = json.Unmarshal(raw, &fields)
		}
		if len(fields) == 0 {
			return "it reported no override_fields, so it would replace each section given whole instead of only the listed fields"
		}
		return ""
	}
	known := reflect.TypeOf(cliRuntimeSettingsOverride{})
	var dropped []string
	for key, raw := range sent {
		if key == "override_fields" || !cliJSONValueGiven(raw) {
			continue
		}
		if _, ok := cliJSONStructField(known, key); !ok {
			continue
		}
		present := false
		for _, name := range append([]string{key}, cliRuntimeOverrideSectionAliases[key]...) {
			if _, ok := echoed[name]; ok {
				present = true
				break
			}
		}
		if !present {
			dropped = append(dropped, key)
		}
	}
	if len(dropped) == 0 {
		return ""
	}
	sort.Strings(dropped)
	return "it did not report " + strings.Join(dropped, ", ") + " in the run's runtime settings, so the run would start without them"
}

// cliJSONValueGiven reports a JSON value other than null, false, zero, an
// empty string, an empty list or an empty object.
func cliJSONValueGiven(raw json.RawMessage) bool {
	switch strings.TrimSpace(string(raw)) {
	case "", "null", "false", "0", `""`, "[]", "{}":
		return false
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) == nil {
		return len(object) > 0
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		return len(list) > 0
	}
	return true
}

// runtimeOverrideCreateRefusal reports a create-test refusal (400 or 403)
// that refuses the runtime overrides themselves: an unknown override_fields
// path, a literal mixed with a secret reference, a redaction marker, a
// reserved secret name, a service account's (or an unattributed actor's)
// typed credential, or a value the script with the overrides applied fails
// validation on (group[0]: config.pacing.type must be ..., config.base_url
// is empty, config.http.quic.KEY is not a script setting, build redaction
// config: redaction rule[0] pattern is required). Retrying will not help, so
// it exits 2; any other refusal (a quota retry, a missing permission) keeps
// its usual classification.
func runtimeOverrideCreateRefusal(status int, body string) bool {
	if status != http.StatusBadRequest && status != http.StatusForbidden {
		return false
	}
	lower := strings.ToLower(body)
	for _, marker := range []string{
		"runtime override",
		"runtime_settings",
		"runtime settings",
		"override_fields",
		"cannot create project secrets from runtime credentials",
		"runtime credentials cannot create project secrets",
		// Script validation of the effective configuration names the field
		// (config.FIELD) after the group ("group[0]: config.base_url ...").
		": config.",
		"build redaction config",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// runtimeOverridesRefusedError is a create-test refusal of the runtime
// overrides (a configuration error, exit 2), after which the script uploaded
// for the run is deleted.
type runtimeOverridesRefusedError struct{ message string }

func (e *runtimeOverridesRefusedError) Error() string { return e.message }
