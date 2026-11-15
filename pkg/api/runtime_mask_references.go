package api

import (
	"reflect"
)

// Masked projections that keep secret reference names.
//
// A value that is only a {{secret.NAME}} reference names a secret rather than
// holding one. The masked forms below are maskRuntimeSettings with such
// references copied back, so a projection that is compared, exported or kept
// for recovery still says which secret a leaf binds. Every other credential
// value stays masked.

// isRuntimeSecretReferenceName accepts a project-secret reference (alone or
// after an Authorization scheme) or one exact controller-reserved reference.
func isRuntimeSecretReferenceName(value string) bool {
	return isExecutionPlanSchemedSecretReference(value) || isReservedRuntimeOverrideSecretReference(value)
}

// maskRuntimeSettingsKeepingReferences is maskRuntimeSettings with every
// project and controller-reserved reference kept. It is for controller-side
// forms only (a revision digest, a recovery copy): a reserved name is internal
// and never leaves the controller in a response.
func maskRuntimeSettingsKeepingReferences(o *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	return keepRuntimeSecretReferences(maskRuntimeSettings(o), o, isRuntimeSecretReferenceName)
}

// maskRuntimeSettingsPortable is maskRuntimeSettings with project-secret
// references kept: the form a library bundle carries, so a scenario imported
// elsewhere keeps binding the secrets it named. Controller-reserved references
// stay masked; they name this controller's sealed copies.
func maskRuntimeSettingsPortable(o *RuntimeSettingsOverride) *RuntimeSettingsOverride {
	return keepRuntimeSecretReferences(maskRuntimeSettings(o), o, isExecutionPlanSchemedSecretReference)
}

func maskStoredScenarioPortable(scenario *StoredScenario) *StoredScenario {
	return maskStoredScenarioWith(scenario, maskRuntimeSettingsPortable)
}

func maskStoredScenarioKeepingReferences(scenario *StoredScenario) *StoredScenario {
	return maskStoredScenarioWith(scenario, maskRuntimeSettingsKeepingReferences)
}

// keepRuntimeSecretReferences copies into masked (a masked clone of original)
// every string leaf of original that keep accepts and the mask changed. The
// mask only replaces values, so the two trees have the same shape.
func keepRuntimeSecretReferences(masked, original *RuntimeSettingsOverride, keep func(string) bool) *RuntimeSettingsOverride {
	if masked == nil || original == nil {
		return masked
	}
	restoreSecretReferenceLeaves(reflect.ValueOf(masked).Elem(), reflect.ValueOf(original).Elem(), keep)
	return masked
}

func restoreSecretReferenceLeaves(dst, src reflect.Value, keep func(string) bool) {
	if !dst.IsValid() || !src.IsValid() || dst.Type() != src.Type() {
		return
	}
	switch dst.Kind() {
	case reflect.String:
		if dst.CanSet() && dst.String() != src.String() && keep(src.String()) {
			dst.SetString(src.String())
		}
	case reflect.Pointer:
		if !dst.IsNil() && !src.IsNil() {
			restoreSecretReferenceLeaves(dst.Elem(), src.Elem(), keep)
		}
	case reflect.Struct:
		for i := 0; i < dst.NumField(); i++ {
			if dst.Type().Field(i).IsExported() {
				restoreSecretReferenceLeaves(dst.Field(i), src.Field(i), keep)
			}
		}
	case reflect.Slice, reflect.Array:
		if dst.Len() != src.Len() {
			return
		}
		for i := 0; i < dst.Len(); i++ {
			restoreSecretReferenceLeaves(dst.Index(i), src.Index(i), keep)
		}
	case reflect.Interface:
		if dst.IsNil() || src.IsNil() || !dst.CanSet() {
			return
		}
		if text, ok := src.Elem().Interface().(string); ok {
			if current, isText := dst.Elem().Interface().(string); isText && current != text && keep(text) {
				dst.Set(src.Elem())
			}
			return
		}
		copied := reflect.New(dst.Elem().Type()).Elem()
		copied.Set(dst.Elem())
		restoreSecretReferenceLeaves(copied, src.Elem(), keep)
		dst.Set(copied)
	case reflect.Map:
		if dst.IsNil() || src.IsNil() {
			return
		}
		for _, key := range src.MapKeys() {
			current := dst.MapIndex(key)
			if !current.IsValid() {
				continue
			}
			copied := reflect.New(current.Type()).Elem()
			copied.Set(current)
			restoreSecretReferenceLeaves(copied, src.MapIndex(key), keep)
			dst.SetMapIndex(key, copied)
		}
	}
}

// rewriteRuntimeStringLeaves replaces, in place, every exported string leaf of
// o (struct fields, list elements, map values) with rewrite's result.
func rewriteRuntimeStringLeaves(o *RuntimeSettingsOverride, rewrite func(string) string) {
	if o == nil {
		return
	}
	rewriteStringLeaves(reflect.ValueOf(o).Elem(), rewrite)
}

func rewriteStringLeaves(v reflect.Value, rewrite func(string) string) {
	switch v.Kind() {
	case reflect.String:
		if v.CanSet() {
			if next := rewrite(v.String()); next != v.String() {
				v.SetString(next)
			}
		}
	case reflect.Pointer:
		if !v.IsNil() {
			rewriteStringLeaves(v.Elem(), rewrite)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				rewriteStringLeaves(v.Field(i), rewrite)
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			rewriteStringLeaves(v.Index(i), rewrite)
		}
	case reflect.Interface:
		if v.IsNil() || !v.CanSet() {
			return
		}
		copied := reflect.New(v.Elem().Type()).Elem()
		copied.Set(v.Elem())
		rewriteStringLeaves(copied, rewrite)
		v.Set(copied)
	case reflect.Map:
		if v.IsNil() {
			return
		}
		for _, key := range v.MapKeys() {
			copied := reflect.New(v.Type().Elem()).Elem()
			copied.Set(v.MapIndex(key))
			rewriteStringLeaves(copied, rewrite)
			v.SetMapIndex(key, copied)
		}
	}
}
