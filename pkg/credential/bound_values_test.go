package credential

import (
	"encoding/json"
	"errors"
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

// TestCheckBoundValueNameParityTable classifies every name in the parity table
// the dashboard's secretBoundValues.test.ts reads too, so the client policy
// (boundValueNameIssue) and the controller's cannot drift apart.
func TestCheckBoundValueNameParityTable(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("testdata", "bound_value_names.json"))
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Accepted   []string `json:"accepted"`
		Reserved   []string `json:"reserved"`
		Credential []string `json:"credential"`
		Grammar    []string `json:"grammar"`
	}
	if err := json.Unmarshal(source, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Accepted) == 0 || len(table.Reserved) == 0 || len(table.Credential) == 0 || len(table.Grammar) == 0 {
		t.Fatalf("parity table has an empty class: %+v", table)
	}
	for _, name := range table.Accepted {
		if got, err := CheckBoundValueName(name); err != nil || got != strings.ToLower(name) {
			t.Errorf("CheckBoundValueName(%q) = %q, %v; want accepted", name, got, err)
		}
	}
	for class, names := range map[string][]string{
		"reserved":                table.Reserved,
		"looks like a credential": table.Credential,
	} {
		for _, name := range names {
			if _, err := CheckBoundValueName(name); err == nil || !strings.Contains(err.Error(), class) {
				t.Errorf("CheckBoundValueName(%q) = %v; want an error containing %q", name, err, class)
			}
		}
	}
	for _, name := range table.Grammar {
		if _, err := CheckBoundValueName(name); !errors.Is(err, ErrBoundValueNameGrammar) {
			t.Errorf("CheckBoundValueName(%q) = %v; want ErrBoundValueNameGrammar", name, err)
		}
	}
}
