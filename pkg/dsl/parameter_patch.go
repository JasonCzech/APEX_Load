package dsl

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
)

// ParameterPatch overrides some fields of one script parameter. A nil
// pointer inherits the lower layer; a non-nil pointer sets the field, also to
// its zero value. name, type, scope, scope_id and random_algorithm are never
// overridable and have no field here.
type ParameterPatch struct {
	FormatDialect     *string   `json:"format_dialect,omitempty"`
	Update            *string   `json:"update,omitempty"`
	Selection         *string   `json:"selection,omitempty"`
	OnExhaustion      *string   `json:"on_exhaustion,omitempty"`
	SameLineAs        *string   `json:"same_line_as,omitempty"`
	DataSource        *string   `json:"data_source,omitempty"`
	Column            *string   `json:"column,omitempty"`
	StartRow          *int      `json:"start_row,omitempty"`
	BlockSize         *int      `json:"block_size,omitempty"`
	AutoAllocate      *bool     `json:"auto_allocate,omitempty"`
	ValueForEachVUser *bool     `json:"value_for_each_vuser,omitempty"`
	Format            *string   `json:"format,omitempty"`
	Timezone          *string   `json:"timezone,omitempty"`
	OffsetSeconds     *int      `json:"offset_seconds,omitempty"`
	Min               *int      `json:"min,omitempty"`
	Max               *int      `json:"max,omitempty"`
	Start             *int      `json:"start,omitempty"`
	End               *int      `json:"end,omitempty"`
	Step              *int      `json:"step,omitempty"`
	Length            *int      `json:"length,omitempty"`
	Charset           *string   `json:"charset,omitempty"`
	PadWidth          *int      `json:"pad_width,omitempty"`
	PadChar           *string   `json:"pad_char,omitempty"`
	Values            *[]string `json:"values,omitempty"`
	Seed              *int64    `json:"seed,omitempty"`
	// rejected holds JSON keys that are not overridable fields. It is never
	// marshalled; validation reports each one.
	rejected []string
}

type ParameterPatchIssue struct {
	Parameter string `json:"parameter"`
	Field     string `json:"field,omitempty"`
	Layer     string `json:"layer,omitempty"`
	Code      string `json:"code"`
	Message   string `json:"message"`
}

const (
	ParameterPatchUnknownParameter    = "unknown_parameter"
	ParameterPatchFieldNotOverridable = "field_not_overridable"
	ParameterPatchUnknownField        = "unknown_field"
	ParameterPatchFieldNotApplicable  = "field_not_applicable_to_type"
	ParameterPatchDuplicateParameter  = "duplicate_parameter"
)

type ParameterPatchLayer struct {
	Name    string // "scenario" | "plan_entry" | "run"
	Patches map[string]ParameterPatch
}

type ParameterPatchResult struct {
	Parameters []Parameter                  // clone of the input with every layer applied
	Merged     map[string]ParameterPatch    // keyed by the script's own parameter name; field-wise overlay of all layers
	Sources    map[string]map[string]string // parameter name -> JSON field name -> layer that set the effective value
	Issues     []ParameterPatchIssue
}

type patchFieldInfo struct {
	structIndex int
	goName      string
	jsonName    string
}

type patchMetadata struct {
	fields           []patchFieldInfo
	byJSONName       map[string]patchFieldInfo
	nonOverridable   map[string]bool
	fieldTypesByJSON map[string][]string
}

var parameterFieldTypes = sync.OnceValue(func() map[string][]string {
	doc := ParameterCatalog()
	out := make(map[string][]string, len(doc.Fields))
	for _, f := range doc.Fields {
		out[f.Name] = slices.Clone(f.Types)
	}
	return out
})

var parameterPatchMeta = sync.OnceValue(func() patchMetadata {
	t := reflect.TypeOf(ParameterPatch{})
	fields := make([]patchFieldInfo, 0, t.NumField())
	byJSON := make(map[string]patchFieldInfo, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		jsonName, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if jsonName == "" || jsonName == "-" {
			continue
		}
		info := patchFieldInfo{
			structIndex: i,
			goName:      f.Name,
			jsonName:    jsonName,
		}
		fields = append(fields, info)
		byJSON[jsonName] = info
	}

	doc := ParameterCatalog()
	nonOverridable := make(map[string]bool)
	for _, f := range doc.Fields {
		if !f.Overridable {
			nonOverridable[f.Name] = true
		}
	}

	return patchMetadata{
		fields:           fields,
		byJSONName:       byJSON,
		nonOverridable:   nonOverridable,
		fieldTypesByJSON: parameterFieldTypes(),
	}
})

// UnmarshalJSON decodes an object into ParameterPatch. Absent and explicit null
// values both leave the pointer nil (inherit). Unknown or non-overridable JSON
// keys are recorded on the patch so validation can report them cleanly.
func (p *ParameterPatch) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil {
		*p = ParameterPatch{}
		return nil
	}

	meta := parameterPatchMeta()
	var rejected []string
	hasFilteredOut := false
	filtered := make(map[string]json.RawMessage, len(raw))
	for k, v := range raw {
		if _, ok := meta.byJSONName[k]; ok {
			filtered[k] = v
			continue
		}
		if strings.TrimSpace(string(v)) == "null" {
			hasFilteredOut = true
			continue
		}
		rejected = append(rejected, k)
		if _, okLower := meta.byJSONName[strings.ToLower(k)]; okLower {
			hasFilteredOut = true
		}
	}

	decodeBytes := data
	if hasFilteredOut {
		encoded, err := json.Marshal(filtered)
		if err != nil {
			return err
		}
		decodeBytes = encoded
	}

	type plain ParameterPatch
	var decoded plain
	if err := json.Unmarshal(decodeBytes, &decoded); err != nil {
		return err
	}
	slices.Sort(rejected)
	*p = ParameterPatch(decoded)
	p.rejected = rejected
	return nil
}

// Fields returns the JSON field names set on this patch, in struct order.
func (p ParameterPatch) Fields() []string {
	meta := parameterPatchMeta()
	v := reflect.ValueOf(p)
	var fields []string
	for _, info := range meta.fields {
		if !v.Field(info.structIndex).IsNil() {
			fields = append(fields, info.jsonName)
		}
	}
	return fields
}

// IsEmpty reports whether the patch sets no fields and carries no rejected keys.
func (p ParameterPatch) IsEmpty() bool {
	if len(p.rejected) > 0 {
		return false
	}
	v := reflect.ValueOf(p)
	for _, info := range parameterPatchMeta().fields {
		if !v.Field(info.structIndex).IsNil() {
			return false
		}
	}
	return true
}

// ValidateRejectedKeys returns an error if the patch carried unknown or
// non-overridable JSON keys when decoded.
func (p ParameterPatch) ValidateRejectedKeys() error {
	rejected := p.Rejected()
	if len(rejected) == 0 {
		return nil
	}
	meta := parameterPatchMeta()
	msgs := make([]string, 0, len(rejected))
	for _, rejKey := range rejected {
		if meta.nonOverridable[strings.ToLower(rejKey)] {
			msgs = append(msgs, fmt.Sprintf("%s cannot be overridden", rejKey))
		} else {
			msgs = append(msgs, fmt.Sprintf("%s is not a parameter field", rejKey))
		}
	}
	return fmt.Errorf("%s", strings.Join(msgs, "; "))
}

// Rejected returns a sorted copy of unknown or non-overridable JSON keys
// encountered while decoding the patch.
func (p ParameterPatch) Rejected() []string {
	if len(p.rejected) == 0 {
		return nil
	}
	out := slices.Clone(p.rejected)
	slices.Sort(out)
	return out
}

func cloneReflectPtr(ptr reflect.Value) reflect.Value {
	if ptr.IsNil() {
		return reflect.Zero(ptr.Type())
	}
	elem := ptr.Elem()
	cloned := reflect.New(elem.Type())
	if elem.Kind() == reflect.Slice {
		if !elem.IsNil() {
			cp := reflect.MakeSlice(elem.Type(), elem.Len(), elem.Len())
			reflect.Copy(cp, elem)
			cloned.Elem().Set(cp)
		}
	} else {
		cloned.Elem().Set(elem)
	}
	return cloned
}

func cloneParameterPatch(p ParameterPatch) ParameterPatch {
	out := p
	out.rejected = slices.Clone(p.rejected)
	v := reflect.ValueOf(&out).Elem()
	for _, info := range parameterPatchMeta().fields {
		fv := v.Field(info.structIndex)
		if fv.IsNil() {
			continue
		}
		fv.Set(cloneReflectPtr(fv))
	}
	return out
}

// CloneParameterPatches deep-copies a map of parameter patches.
func CloneParameterPatches(in map[string]ParameterPatch) map[string]ParameterPatch {
	if in == nil {
		return nil
	}
	out := make(map[string]ParameterPatch, len(in))
	for k, v := range in {
		out[k] = cloneParameterPatch(v)
	}
	return out
}

func cloneParametersForPatch(params []Parameter) []Parameter {
	if params == nil {
		return nil
	}
	out := make([]Parameter, len(params))
	for i, p := range params {
		out[i] = p
		if p.Values != nil {
			out[i].Values = slices.Clone(p.Values)
		}
		if p.Seed != nil {
			seed := *p.Seed
			out[i].Seed = &seed
		}
	}
	return out
}

func applyParameterPatchesSingleLayer(
	params []Parameter,
	layerName string,
	patches map[string]ParameterPatch,
	merged map[string]ParameterPatch,
	sources map[string]map[string]string,
) ([]Parameter, []ParameterPatchIssue) {
	out := cloneParametersForPatch(params)
	if len(patches) == 0 {
		return out, nil
	}

	meta := parameterPatchMeta()
	index := make(map[string]int, len(out))
	for i, p := range out {
		norm := strings.ToLower(strings.TrimSpace(p.Name))
		if norm == "" {
			continue
		}
		if _, exists := index[norm]; !exists {
			index[norm] = i
		}
	}

	keys := make([]string, 0, len(patches))
	for k := range patches {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var issues []ParameterPatchIssue
	seenNorm := make(map[string]bool, len(keys))
	for _, key := range keys {
		patch := patches[key]
		normKey := strings.ToLower(strings.TrimSpace(key))
		idx, found := index[normKey]

		if normKey != "" && seenNorm[normKey] {
			paramName := strings.TrimSpace(key)
			if found {
				paramName = out[idx].Name
			}
			issues = append(issues, ParameterPatchIssue{
				Parameter: paramName,
				Layer:     layerName,
				Code:      ParameterPatchDuplicateParameter,
				Message:   fmt.Sprintf("parameter %q is patched more than once", paramName),
			})
			continue
		}
		if normKey != "" {
			seenNorm[normKey] = true
		}

		if !found {
			issues = append(issues, ParameterPatchIssue{
				Parameter: strings.TrimSpace(key),
				Layer:     layerName,
				Code:      ParameterPatchUnknownParameter,
				Message:   fmt.Sprintf("parameter %q is not defined by the script", key),
			})
			continue
		}

		param := &out[idx]
		paramName := param.Name
		for _, rejKey := range patch.Rejected() {
			if meta.nonOverridable[strings.ToLower(rejKey)] {
				issues = append(issues, ParameterPatchIssue{
					Parameter: paramName,
					Field:     rejKey,
					Layer:     layerName,
					Code:      ParameterPatchFieldNotOverridable,
					Message:   fmt.Sprintf("parameter %q: %s cannot be overridden", paramName, rejKey),
				})
			} else {
				issues = append(issues, ParameterPatchIssue{
					Parameter: paramName,
					Field:     rejKey,
					Layer:     layerName,
					Code:      ParameterPatchUnknownField,
					Message:   fmt.Sprintf("parameter %q: %s is not a parameter field", paramName, rejKey),
				})
			}
		}

		canonicalType := CanonicalParameterType(param.Type)
		typeLabel := canonicalType
		if typeLabel == "" {
			typeLabel = strings.TrimSpace(param.Type)
		}
		patchVal := reflect.ValueOf(patch)
		paramElem := reflect.ValueOf(param).Elem()

		for _, info := range meta.fields {
			srcField := patchVal.Field(info.structIndex)
			if srcField.IsNil() {
				continue
			}
			allowedTypes := meta.fieldTypesByJSON[info.jsonName]
			if len(allowedTypes) > 0 && !slices.Contains(allowedTypes, canonicalType) {
				issues = append(issues, ParameterPatchIssue{
					Parameter: paramName,
					Field:     info.jsonName,
					Layer:     layerName,
					Code:      ParameterPatchFieldNotApplicable,
					Message:   fmt.Sprintf("parameter %q: %s does not apply to %s parameters", paramName, info.jsonName, typeLabel),
				})
				continue
			}

			dstField := paramElem.FieldByName(info.goName)
			switch dstField.Kind() {
			case reflect.Pointer:
				dstField.Set(cloneReflectPtr(srcField))
			case reflect.Slice:
				elem := srcField.Elem()
				if elem.IsNil() {
					dstField.Set(reflect.Zero(elem.Type()))
				} else {
					cp := reflect.MakeSlice(elem.Type(), elem.Len(), elem.Len())
					reflect.Copy(cp, elem)
					dstField.Set(cp)
				}
			default:
				dstField.Set(srcField.Elem())
			}

			if merged != nil {
				mp := merged[paramName]
				reflect.ValueOf(&mp).Elem().Field(info.structIndex).Set(cloneReflectPtr(srcField))
				merged[paramName] = mp
			}
			if sources != nil {
				if sources[paramName] == nil {
					sources[paramName] = make(map[string]string)
				}
				sources[paramName][info.jsonName] = layerName
			}
		}
	}

	return out, issues
}

// ApplyParameterPatches applies one layer of sparse patches onto a clone of params.
func ApplyParameterPatches(params []Parameter, patches map[string]ParameterPatch) ([]Parameter, []ParameterPatchIssue) {
	return applyParameterPatchesSingleLayer(params, "", patches, nil, nil)
}

// ApplyParameterPatchLayers applies ordered patch layers onto params and records
// the merged effective patches, per-field winning layer provenance, and issues.
func ApplyParameterPatchLayers(params []Parameter, layers []ParameterPatchLayer) ParameterPatchResult {
	current := cloneParametersForPatch(params)
	merged := make(map[string]ParameterPatch)
	sources := make(map[string]map[string]string)
	var allIssues []ParameterPatchIssue

	for _, layer := range layers {
		if len(layer.Patches) == 0 {
			continue
		}
		var layerIssues []ParameterPatchIssue
		current, layerIssues = applyParameterPatchesSingleLayer(current, layer.Name, layer.Patches, merged, sources)
		allIssues = append(allIssues, layerIssues...)
	}

	return ParameterPatchResult{
		Parameters: current,
		Merged:     merged,
		Sources:    sources,
		Issues:     allIssues,
	}
}
