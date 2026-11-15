package api

import (
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// runtimeTypedCredentialSections are the runtime override sections whose
// credentials the seal, mask, reconcile and plan paths handle as typed
// structs. Every other section's credential leaves come from
// runtimeProtocolCredentialLeaves, where stringLeaf takes the secret kind
// from the same catalog flag.
var runtimeTypedCredentialSections = []string{"http", "soap", "browser_config"}

// runtimeCatalogSecretField is one string field of a typed runtime override
// section whose scenario-scoped config catalog entry is flagged Secret. The
// seal (protectRuntimeOverrideSecrets), masked read (maskRuntimeSettings),
// reconcile (reconcileGroupRuntimeSecrets) and plan rule
// (executionPlanTypedCredentials) treat exactly these fields as credentials,
// so flagging a catalog field Secret is all it takes to make a field one.
type runtimeCatalogSecretField struct {
	// path is the override path (browser_config.proxy.password).
	path string
	// sealPath names the field in the derived runtime secret name: the
	// catalog path without "config." (browser.proxy.password). It must not
	// change, or a sealed reference would point at a name never written.
	sealPath string
	// location is the field's place in the override's JSON.
	location []any
	// steps are the struct field indices from the section struct to the
	// string field; pointers between them are followed.
	steps []int
	// referenceOnly marks a field the DSL accepts only as one whole
	// project-secret reference (browser storage state, the session JWT
	// private key: catalog_browser_validation.go, browser_session.go). Such
	// a reference is kept verbatim on every masked read, so stored content
	// hashes and exports keep their binding.
	referenceOnly bool
}

// runtimeReferenceOnlySecretPaths lists the override paths the DSL accepts
// only as a whole project-secret reference.
var runtimeReferenceOnlySecretPaths = map[string]bool{
	"browser_config.storage_state":           true,
	"browser_config.session.jwt.private_key": true,
}

// in returns the field inside section (a pointer to the section struct), or
// nil when section or a pointer on the way to the field is nil.
func (field runtimeCatalogSecretField) in(section any) *string {
	value := reflect.ValueOf(section)
	if !value.IsValid() {
		return nil
	}
	for _, step := range field.steps {
		for value.Kind() == reflect.Pointer {
			if value.IsNil() {
				return nil
			}
			value = value.Elem()
		}
		value = value.Field(step)
	}
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.String || !value.CanAddr() {
		return nil
	}
	return value.Addr().Interface().(*string)
}

// runtimeCatalogSecretFieldsFrom derives the typed sections' credential
// fields from catalog entries, by section, in catalog order. A Secret entry
// of a typed section that names no string field is returned in unresolved.
func runtimeCatalogSecretFieldsFrom(entries []dsl.ConfigFieldMeta) (fields map[string][]runtimeCatalogSecretField, unresolved []string) {
	overrideType := reflect.TypeOf(RuntimeSettingsOverride{})
	fields = map[string][]runtimeCatalogSecretField{}
	for _, entry := range entries {
		if !entry.Secret || !slices.Contains(entry.Scopes, dsl.ConfigScopeScenario) {
			continue
		}
		sealPath, ok := strings.CutPrefix(entry.Path, "config.")
		if !ok {
			continue
		}
		path := sealPath
		if tail, isBrowser := strings.CutPrefix(sealPath, "browser."); isBrowser {
			path = "browser_config." + tail
		}
		segments := strings.Split(path, ".")
		if !slices.Contains(runtimeTypedCredentialSections, segments[0]) {
			continue
		}
		section, ok := runtimeJSONField(overrideType, segments[0])
		if !ok {
			unresolved = append(unresolved, entry.Path)
			continue
		}
		steps, ok := runtimeJSONFieldSteps(section.Type, segments[1:])
		if !ok {
			unresolved = append(unresolved, entry.Path)
			continue
		}
		location := make([]any, len(segments))
		for index, segment := range segments {
			location[index] = segment
		}
		fields[segments[0]] = append(fields[segments[0]], runtimeCatalogSecretField{
			path:          path,
			sealPath:      sealPath,
			location:      location,
			steps:         steps,
			referenceOnly: runtimeReferenceOnlySecretPaths[path],
		})
	}
	return fields, unresolved
}

// runtimeCatalogSecretFields is runtimeCatalogSecretFieldsFrom over the
// config catalog.
var runtimeCatalogSecretFields = sync.OnceValue(func() map[string][]runtimeCatalogSecretField {
	fields, _ := runtimeCatalogSecretFieldsFrom(dsl.ConfigCatalog())
	return fields
})

// runtimeCatalogSecretFieldsOf returns the credential fields of one typed
// section (http, soap, browser_config).
func runtimeCatalogSecretFieldsOf(section string) []runtimeCatalogSecretField {
	return runtimeCatalogSecretFields()[section]
}

// runtimeJSONField finds the exported struct field of typ (after pointers)
// whose JSON name is name.
func runtimeJSONField(typ reflect.Type, name string) (reflect.StructField, bool) {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return reflect.StructField{}, false
	}
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		if !field.IsExported() || field.Anonymous {
			continue
		}
		if tag, _, _ := strings.Cut(field.Tag.Get("json"), ","); tag == name {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

// runtimeJSONFieldSteps resolves a JSON path inside typ to struct field
// indices ending at a string field.
func runtimeJSONFieldSteps(typ reflect.Type, segments []string) ([]int, bool) {
	steps := make([]int, 0, len(segments))
	for _, segment := range segments {
		field, ok := runtimeJSONField(typ, segment)
		if !ok {
			return nil, false
		}
		steps = append(steps, field.Index[0])
		typ = field.Type
	}
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	return steps, len(steps) > 0 && typ.Kind() == reflect.String
}
