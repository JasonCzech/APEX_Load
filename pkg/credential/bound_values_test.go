package credential

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSecretReferenceTarget(t *testing.T) {
	maxName := strings.Repeat("A", MaxLogicalNameBytes-len(":u"))
	cases := []struct {
		raw       string
		wantName  string
		wantField string
		wantErr   bool
	}{
		{raw: "CRM_LOGIN", wantName: "CRM_LOGIN"},
		{raw: " crm.login ", wantName: "CRM_LOGIN"},
		{raw: "db-login", wantName: "DB_LOGIN"},
		{raw: "CRM_LOGIN:username", wantName: "CRM_LOGIN", wantField: "username"},
		{raw: "crm.login:UserName", wantName: "CRM_LOGIN", wantField: "username"},
		{raw: "CRM_LOGIN:client_id2", wantName: "CRM_LOGIN", wantField: "client_id2"},
		{raw: maxName + ":u", wantName: maxName, wantField: "u"},
		{raw: maxName + "A:u", wantErr: true},
		{raw: "CRM_LOGIN:", wantErr: true},
		{raw: ":username", wantErr: true},
		{raw: "CRM_LOGIN:user:name", wantErr: true},
		{raw: "CRM_LOGIN :username", wantErr: true},
		{raw: "CRM_LOGIN: username", wantErr: true},
		{raw: "CRM_LOGIN:1user", wantErr: true},
		{raw: "CRM_LOGIN:user-name", wantErr: true},
		{raw: "CRM_LOGIN:" + strings.Repeat("a", MaxBoundValueNameBytes+1), wantErr: true},
		{raw: "CRM LOGIN", wantErr: true},
		{raw: "", wantErr: true},
	}
	for _, tc := range cases {
		name, field, err := ParseSecretReferenceTarget(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseSecretReferenceTarget(%q) = %q, %q, nil; want error", tc.raw, name, field)
			}
			continue
		}
		if err != nil || name != tc.wantName || field != tc.wantField {
			t.Errorf("ParseSecretReferenceTarget(%q) = %q, %q, %v; want %q, %q", tc.raw, name, field, err, tc.wantName, tc.wantField)
		}
	}
}

func TestCheckBoundValueName(t *testing.T) {
	allowed := map[string]string{
		"username":    "username",
		"UserName":    "username",
		"domain":      "domain",
		"client_id":   "client_id",
		"clientId":    "clientid",
		"tenant":      "tenant",
		"email":       "email",
		"accountName": "accountname",
		"region":      "region",
	}
	for raw, want := range allowed {
		got, err := CheckBoundValueName(raw)
		if err != nil || got != want {
			t.Errorf("CheckBoundValueName(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	refused := map[string]string{
		"value":         "reserved",
		"Secret":        "reserved",
		"name":          "reserved",
		"password":      "looks like a credential",
		"api_key":       "looks like a credential",
		"token":         "looks like a credential",
		"client_secret": "looks like a credential",
		"session_id":    "looks like a credential",
		"dbPassword":    "looks like a credential",
		"userpassword":  "looks like a credential",
		"adminpwd":      "looks like a credential",
		"secretkey":     "looks like a credential",
		"privkey":       "looks like a credential",
		"pin":           "looks like a credential",
		"otp":           "looks like a credential",
		"bearer":        "looks like a credential",
		"jwt":           "looks like a credential",
		"accessToken":   "looks like a credential",
		"apiKey":        "looks like a credential",
		"1st":           "must start with a letter",
		"":              "must start with a letter",
	}
	for raw, want := range refused {
		if _, err := CheckBoundValueName(raw); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("CheckBoundValueName(%q) error = %v; want it to mention %q", raw, err, want)
		}
	}
}

// The dashboard applies the same bound value name policy before it submits
// (dashboard/src/components/secretBoundValues.ts). This table, read by both
// suites, pins the two to one answer per name.
func TestBoundValueNameParityTable(t *testing.T) {
	path := filepath.Join("testdata", "bound_value_names.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Comment string `json:"comment"`
		Names   []struct {
			Name    string `json:"name"`
			Allowed *bool  `json:"allowed"`
		} `json:"names"`
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	update := os.Getenv("APEXLOAD_UPDATE_BOUND_VALUE_NAMES") == "1"
	for index, entry := range table.Names {
		_, err := CheckBoundValueName(entry.Name)
		allowed := err == nil
		if update {
			table.Names[index].Allowed = &allowed
			continue
		}
		if entry.Allowed == nil || *entry.Allowed != allowed {
			t.Errorf("%q: table says allowed=%v, CheckBoundValueName says %v (%v)", entry.Name, entry.Allowed, allowed, err)
		}
	}
	if update {
		encoded, err := json.MarshalIndent(table, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(encoded, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
