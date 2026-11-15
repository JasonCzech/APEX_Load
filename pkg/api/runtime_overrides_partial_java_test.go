package api

import (
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// javaVuserConfigFieldByTag returns the dsl.JavaVuserConfig field carrying a
// RuntimeJavaVuserOverride JSON name.
func javaVuserConfigFieldByTag(t *testing.T, cfg *dsl.JavaVuserConfig, tag string) reflect.Value {
	t.Helper()
	field, ok := findStructFieldByJSONTag(reflect.TypeOf(*cfg), tag)
	if !ok {
		t.Fatalf("dsl.JavaVuserConfig has no %q field", tag)
	}
	return reflect.ValueOf(cfg).Elem().FieldByIndex(field.Index)
}

// nonZeroJavaVuserOverrideValue builds a distinct non-zero value for one
// RuntimeJavaVuserOverride field kind.
func nonZeroJavaVuserOverrideValue(t *testing.T, typ reflect.Type, tag string) reflect.Value {
	t.Helper()
	switch typ.Kind() {
	case reflect.String:
		if tag == "jvm_sharing" {
			return reflect.ValueOf(dsl.JavaVuserJVMSharingShared)
		}
		return reflect.ValueOf("override-" + tag)
	case reflect.Int:
		return reflect.ValueOf(4321)
	case reflect.Slice:
		if tag == "additional_vm_parameters" {
			return reflect.ValueOf([]string{"-Xss2m"})
		}
		return reflect.ValueOf([]string{"override-" + tag})
	case reflect.Pointer:
		if typ.Elem().Kind() == reflect.Bool {
			value := true
			return reflect.ValueOf(&value)
		}
	}
	t.Fatalf("no test value for java_vuser.%s of kind %s; add one", tag, typ)
	return reflect.Value{}
}

func seededJavaVuserConfig() dsl.JavaVuserConfig {
	falseValue := false
	return dsl.JavaVuserConfig{
		Enabled:                 true,
		RunnerCommand:           "java",
		HarnessJar:              "harness.jar",
		WorkDir:                 "/work",
		ClasspathAssets:         []dsl.JavaClasspathAsset{{Entry: "lib/a.jar"}},
		JDKSelection:            "internal",
		JDKHome:                 "/script/jdk",
		AdditionalVMParameters:  []string{"-Xmx256m"},
		Classpath:               []string{"lib/a.jar"},
		UseXBootClasspath:       &falseValue,
		DedicatedClassLoader:    &falseValue,
		SkipParameterEvaluation: &falseValue,
		JVMSharing:              dsl.JavaVuserJVMSharingShared,
		VUsersPerJVM:            7,
		StartupTimeoutMs:        1000,
		ActionTimeoutMs:         2000,
		ParamLeftBrace:          "<",
		ParamRightBrace:         ">",
	}
}

// Every RuntimeJavaVuserOverride field must be applied when listed: set from
// the override, reset to zero when the override carries no value, and no
// sibling touched. A new field without an apply case fails here.
func TestPartialJavaVuserOverrideAppliesEveryLeaf(t *testing.T) {
	overrideType := reflect.TypeOf(RuntimeJavaVuserOverride{})
	if len(javaVuserOverrideFieldNames) != overrideType.NumField() {
		t.Fatalf("javaVuserOverrideFieldNames = %v, want every RuntimeJavaVuserOverride field", javaVuserOverrideFieldNames)
	}
	for i := 0; i < overrideType.NumField(); i++ {
		structField := overrideType.Field(i)
		tag, _, _ := strings.Cut(structField.Tag.Get("json"), ",")
		path := "java_vuser." + tag
		t.Run(tag, func(t *testing.T) {
			var src RuntimeJavaVuserOverride
			want := nonZeroJavaVuserOverrideValue(t, structField.Type, tag)
			reflect.ValueOf(&src).Elem().Field(i).Set(want)

			script := &dsl.Script{Name: "j", Protocol: "java_vuser"}
			script.Config.JavaVuser = seededJavaVuserConfig()
			before := seededJavaVuserConfig()
			if err := applyRuntimeOverrides(script, &RuntimeSettingsOverride{OverrideFields: []string{path}, JavaVuser: &src}); err != nil {
				t.Fatalf("set %s: %v", path, err)
			}
			got := javaVuserConfigFieldByTag(t, &script.Config.JavaVuser, tag)
			if !reflect.DeepEqual(got.Interface(), want.Interface()) {
				t.Fatalf("set %s: got %#v, want %#v", path, got.Interface(), want.Interface())
			}
			// Restore the leaf and compare: no sibling may have moved.
			javaVuserConfigFieldByTag(t, &script.Config.JavaVuser, tag).Set(javaVuserConfigFieldByTag(t, &before, tag))
			if !reflect.DeepEqual(script.Config.JavaVuser, before) {
				t.Fatalf("set %s changed a sibling: got %#v, want %#v", path, script.Config.JavaVuser, before)
			}

			reset := &dsl.Script{Name: "j", Protocol: "java_vuser"}
			reset.Config.JavaVuser = seededJavaVuserConfig()
			if err := applyRuntimeOverrides(reset, &RuntimeSettingsOverride{OverrideFields: []string{path}}); err != nil {
				t.Fatalf("reset %s: %v", path, err)
			}
			if got := javaVuserConfigFieldByTag(t, &reset.Config.JavaVuser, tag); !got.IsZero() {
				t.Fatalf("reset %s: got %#v, want zero", path, got.Interface())
			}
		})
	}
}

func TestPartialJavaVuserDedicatedSharingClearsVUsersPerJVM(t *testing.T) {
	script := &dsl.Script{Name: "j", Protocol: "java_vuser"}
	script.Config.JavaVuser = seededJavaVuserConfig()
	err := applyRuntimeOverrides(script, &RuntimeSettingsOverride{
		OverrideFields: []string{"java_vuser.jvm_sharing"},
		JavaVuser:      &RuntimeJavaVuserOverride{JVMSharing: dsl.JavaVuserJVMSharingDedicated},
	})
	if err != nil {
		t.Fatal(err)
	}
	if script.Config.JavaVuser.JVMSharing != dsl.JavaVuserJVMSharingDedicated || script.Config.JavaVuser.VUsersPerJVM != 0 {
		t.Fatalf("jvm_sharing=dedicated: %#v", script.Config.JavaVuser)
	}
}

// The override leaves stay in step with the catalog's scenario-scoped
// java_vuser paths.
func TestJavaVuserOverrideFieldsMatchCatalogScenarioScope(t *testing.T) {
	var catalog []string
	for _, entry := range dsl.ConfigCatalog() {
		sub, ok := strings.CutPrefix(entry.Path, "config.java_vuser.")
		if ok && !strings.Contains(sub, ".") && slices.Contains(entry.Scopes, dsl.ConfigScopeScenario) {
			catalog = append(catalog, sub)
		}
	}
	fields := append([]string(nil), javaVuserOverrideFieldNames...)
	sort.Strings(catalog)
	sort.Strings(fields)
	if !slices.Equal(catalog, fields) {
		t.Fatalf("catalog scenario java_vuser fields = %v, override fields = %v", catalog, fields)
	}
}

// A listed java_vuser section with no value clears only the override surface;
// the operator-owned runner fields survive.
func TestPartialJavaVuserSectionWithoutValueKeepsOperatorFields(t *testing.T) {
	script := &dsl.Script{Name: "j", Protocol: "java_vuser"}
	script.Config.JavaVuser = seededJavaVuserConfig()
	if err := applyRuntimeOverrides(script, &RuntimeSettingsOverride{OverrideFields: []string{"java_vuser"}}); err != nil {
		t.Fatal(err)
	}
	got := script.Config.JavaVuser
	if !got.Enabled || got.RunnerCommand != "java" || got.HarnessJar != "harness.jar" || got.WorkDir != "/work" || len(got.ClasspathAssets) != 1 {
		t.Fatalf("operator-owned fields changed: %#v", got)
	}
	for _, tag := range javaVuserOverrideFieldNames {
		if value := javaVuserConfigFieldByTag(t, &got, tag); !value.IsZero() {
			t.Fatalf("java_vuser.%s = %#v, want it cleared", tag, value.Interface())
		}
	}
}

func TestPartialJavaVuserOverrideRejectsUnsafeVMParameters(t *testing.T) {
	for _, path := range []string{"java_vuser", "java_vuser.additional_vm_parameters"} {
		for _, parameter := range []string{"-javaagent:/tmp/evil.jar", "not-a-vm-flag"} {
			script := &dsl.Script{Name: "j", Protocol: "java_vuser"}
			script.Config.JavaVuser = seededJavaVuserConfig()
			err := applyRuntimeOverrides(script, &RuntimeSettingsOverride{
				OverrideFields: []string{path},
				JavaVuser:      &RuntimeJavaVuserOverride{AdditionalVMParameters: []string{parameter}},
			})
			if err == nil || !strings.Contains(err.Error(), "additional_vm_parameters") {
				t.Fatalf("%s with %q: error = %v, want a VM-parameter refusal", path, parameter, err)
			}
		}
	}
}
