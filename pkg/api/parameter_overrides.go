package api

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/scrub"
)

const (
	maxParameterOverridesPerGroup     = maxTestGroupParameters // 256, the pre-start cap
	maxParameterOverrideValues        = 10000
	maxParameterOverrideBytesPerGroup = 256 << 10
	maxParameterOverrideStringBytes   = 64 << 10
)

type EffectiveInputsIssue struct {
	Severity  string `json:"severity"` // error | warning
	Code      string `json:"code"`
	Group     string `json:"group,omitempty"`
	Parameter string `json:"parameter,omitempty"`
	Field     string `json:"field,omitempty"`
	Alias     string `json:"alias,omitempty"`
	Layer     string `json:"layer,omitempty"`
	Message   string `json:"message"`
}

// normalizeParameterOverrides trims keys, drops empty patches, and enforces
// the caps. It does not look at the script. label prefixes errors, e.g. "group[2]".
func normalizeParameterOverrides(label string, overrides map[string]dsl.ParameterPatch) (map[string]dsl.ParameterPatch, error) {
	if len(overrides) == 0 {
		return nil, nil
	}

	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	seen := make(map[string]bool, len(keys))
	cleaned := make(map[string]dsl.ParameterPatch, len(keys))
	for _, key := range keys {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			return nil, fmt.Errorf("%s: parameter_overrides has an empty parameter name", label)
		}
		if len(trimmed) > maxTestGroupParameterNameBytes {
			return nil, fmt.Errorf("%s: parameter override name must not exceed %d bytes", label, maxTestGroupParameterNameBytes)
		}
		norm := strings.ToLower(trimmed)
		if seen[norm] {
			return nil, fmt.Errorf("%s: parameter_overrides names %q more than once", label, trimmed)
		}
		seen[norm] = true

		patch := overrides[key]
		if err := patch.ValidateRejectedKeys(); err != nil {
			return nil, fmt.Errorf("%s: parameter %q: %w", label, trimmed, err)
		}
		if patch.IsEmpty() {
			continue
		}
		if patch.Values != nil && len(*patch.Values) > maxParameterOverrideValues {
			return nil, fmt.Errorf("%s: parameter override %q has %d values; at most %d are stored on an override — use a data pool for larger lists", label, trimmed, len(*patch.Values), maxParameterOverrideValues)
		}
		if err := validateParameterPatchValues(label, trimmed, patch); err != nil {
			return nil, err
		}
		cleaned[trimmed] = patch
	}

	if len(cleaned) == 0 {
		return nil, nil
	}
	if len(cleaned) > maxParameterOverridesPerGroup {
		return nil, fmt.Errorf("%s: parameter_overrides supports at most %d parameters (got %d)", label, maxParameterOverridesPerGroup, len(cleaned))
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return nil, fmt.Errorf("%s: marshal parameter_overrides: %w", label, err)
	}
	if len(encoded) > maxParameterOverrideBytesPerGroup {
		return nil, fmt.Errorf("%s: parameter_overrides exceeds the %d-byte limit", label, maxParameterOverrideBytesPerGroup)
	}
	return dsl.CloneParameterPatches(cleaned), nil
}

var (
	ptrStringType      = reflect.TypeOf((*string)(nil))
	ptrStringSliceType = reflect.TypeOf((*[]string)(nil))
)

func validateParameterPatchValues(label, paramName string, patch dsl.ParameterPatch) error {
	v := reflect.ValueOf(patch)
	t := v.Type()
	for i := 0; i < v.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		fv := v.Field(i)
		if fv.IsNil() {
			continue
		}
		fieldName := strings.Split(sf.Tag.Get("json"), ",")[0]
		if fieldName == "" {
			fieldName = sf.Name
		}
		switch fv.Type() {
		case ptrStringType:
			if err := validateParameterOverrideString(label, paramName, fieldName, fv.Elem().String()); err != nil {
				return err
			}
		case ptrStringSliceType:
			for _, elem := range fv.Elem().Interface().([]string) {
				if err := validateParameterOverrideString(label, paramName, fieldName, elem); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateParameterOverrideString(label, paramName, fieldName, val string) error {
	if len(val) > maxParameterOverrideStringBytes {
		return fmt.Errorf("%s: parameter override %q %s exceeds the %d-byte limit", label, paramName, fieldName, maxParameterOverrideStringBytes)
	}
	if strings.Contains(val, maskedScriptSecret) || (scrub.Redacted != "" && strings.Contains(val, scrub.Redacted)) {
		return fmt.Errorf("%s: parameter override %q contains a masked placeholder; enter the real value or remove the field", label, paramName)
	}
	return nil
}

// normalizeGroupParameterOverrides does the same for the group-keyed form
// (plan entries, effective-inputs layers). Group keys are trimmed; two keys
// equal under normalizeEffectiveGroupName are an error.
func normalizeGroupParameterOverrides(label string, overrides map[string]map[string]dsl.ParameterPatch) (map[string]map[string]dsl.ParameterPatch, error) {
	if len(overrides) == 0 {
		return nil, nil
	}

	groupKeys := make([]string, 0, len(overrides))
	for groupKey := range overrides {
		groupKeys = append(groupKeys, groupKey)
	}
	sort.Strings(groupKeys)

	seenGroups := make(map[string]bool, len(groupKeys))
	cleaned := make(map[string]map[string]dsl.ParameterPatch, len(groupKeys))
	for _, groupKey := range groupKeys {
		trimmedGroup := strings.TrimSpace(groupKey)
		if trimmedGroup == "" {
			return nil, fmt.Errorf("%s: parameter_overrides has an empty group name", label)
		}
		normGroup := normalizeEffectiveGroupName(trimmedGroup)
		if seenGroups[normGroup] {
			return nil, fmt.Errorf("%s: parameter_overrides names group %q more than once", label, trimmedGroup)
		}
		seenGroups[normGroup] = true

		normalizedGroup, err := normalizeParameterOverrides(fmt.Sprintf("%s group %q", label, trimmedGroup), overrides[groupKey])
		if err != nil {
			return nil, err
		}
		if len(normalizedGroup) == 0 {
			continue
		}
		cleaned[trimmedGroup] = normalizedGroup
	}

	if len(cleaned) == 0 {
		return nil, nil
	}
	return cleaned, nil
}

func cloneGroupParameterOverrides(in map[string]map[string]dsl.ParameterPatch) map[string]map[string]dsl.ParameterPatch {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]dsl.ParameterPatch, len(in))
	for k, v := range in {
		out[k] = dsl.CloneParameterPatches(v)
	}
	return out
}

func cloneParameterOverrideSources(in map[string]map[string]string) map[string]map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]map[string]string, len(in))
	for param, fields := range in {
		if fields == nil {
			out[param] = nil
			continue
		}
		inner := make(map[string]string, len(fields))
		for field, layer := range fields {
			inner[field] = layer
		}
		out[param] = inner
	}
	return out
}

func cloneEffectiveInputsIssues(in []EffectiveInputsIssue) []EffectiveInputsIssue {
	return slices.Clone(in)
}
