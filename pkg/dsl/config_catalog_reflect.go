package dsl

import (
	"reflect"
	"strconv"
	"strings"
)

// withReflectedValueMetadata fills the metadata the Go type states — Nullable
// for pointer scalars, numeric bounds from jsonschema tags — so the catalog
// cannot drift from ScriptConfig.
func withReflectedValueMetadata(entries []ConfigFieldMeta) []ConfigFieldMeta {
	fields := make(map[string]reflect.StructField)
	collectScriptConfigLeafFields(reflect.TypeOf(ScriptConfig{}), "config", fields)
	for i := range entries {
		field, ok := fields[entries[i].Path]
		if !ok {
			continue
		}
		goType := field.Type
		if goType.Kind() == reflect.Pointer {
			switch goType.Elem().Kind() {
			case reflect.Struct, reflect.Slice, reflect.Map:
			default:
				entries[i].Nullable = true
			}
		}
		applySchemaBounds(&entries[i], field.Tag.Get("jsonschema"))
	}
	return entries
}

// collectScriptConfigLeafFields maps each non-struct JSON leaf under typ to its
// struct field, keyed by the dotted catalog path.
func collectScriptConfigLeafFields(typ reflect.Type, prefix string, out map[string]reflect.StructField) {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if !field.IsExported() {
			continue
		}
		jsonTag := field.Tag.Get("json")
		if jsonTag == "-" {
			continue
		}
		name, _, _ := strings.Cut(jsonTag, ",")
		name = strings.TrimSpace(name)
		if name == "" {
			if field.Anonymous {
				collectScriptConfigLeafFields(field.Type, prefix, out)
			}
			continue
		}
		path := prefix + "." + name
		elem := field.Type
		for elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		if elem.Kind() == reflect.Struct {
			collectScriptConfigLeafFields(elem, path, out)
			continue
		}
		out[path] = field
	}
}

func applySchemaBounds(entry *ConfigFieldMeta, tag string) {
	if entry.Type != ConfigFieldTypeInt && entry.Type != ConfigFieldTypeFloat {
		return
	}
	for _, part := range strings.Split(tag, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		number, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			continue
		}
		switch key {
		case "minimum":
			entry.Min = &number
		case "maximum":
			entry.Max = &number
		case "exclusiveMinimum":
			entry.Min, entry.ExclusiveMin = &number, true
		case "exclusiveMaximum":
			entry.Max, entry.ExclusiveMax = &number, true
		}
	}
}
