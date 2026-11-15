package api

import (
	"testing"

	"github.com/jasonczech/apexload/pkg/dsl"
)

// A partial row that lists the timestamp block with no value turns a script's
// wsu:Timestamp off; listing it with an empty block turns it on with the
// default TTL. Neither touches the script's username token.
func TestPartialOverrideListingTheTimestampBlockTurnsTheTimestampOnOrOff(t *testing.T) {
	script := func(ts *dsl.SOAPTimestampConfig) *dsl.Script {
		s := &dsl.Script{Name: "soap", Protocol: "soap"}
		s.Config.SOAP.WSSecurity = &dsl.SOAPWSSecurityConfig{
			UsernameToken: &dsl.SOAPUsernameTokenConfig{Username: "svc"},
			Timestamp:     ts,
		}
		return s
	}
	t.Run("off", func(t *testing.T) {
		// The editors send the row without a soap section at all.
		for _, section := range []*dsl.SOAPConfig{nil, {}} {
			s := script(&dsl.SOAPTimestampConfig{TTLSeconds: 60})
			override := &RuntimeSettingsOverride{SOAP: section, OverrideFields: []string{"soap.ws_security.timestamp"}}
			if err := applyRuntimeOverrides(s, override); err != nil {
				t.Fatal(err)
			}
			if s.Config.SOAP.WSSecurity == nil || s.Config.SOAP.WSSecurity.Timestamp != nil {
				t.Fatalf("soap %+v: timestamp = %+v, want removed", section, s.Config.SOAP.WSSecurity)
			}
			if s.Config.SOAP.WSSecurity.UsernameToken == nil || s.Config.SOAP.WSSecurity.UsernameToken.Username != "svc" {
				t.Fatalf("username token changed: %+v", s.Config.SOAP.WSSecurity.UsernameToken)
			}
		}
	})
	t.Run("on", func(t *testing.T) {
		s := script(nil)
		override := &RuntimeSettingsOverride{SOAP: &dsl.SOAPConfig{WSSecurity: &dsl.SOAPWSSecurityConfig{Timestamp: &dsl.SOAPTimestampConfig{}}}, OverrideFields: []string{"soap.ws_security.timestamp"}}
		if err := applyRuntimeOverrides(s, override); err != nil {
			t.Fatal(err)
		}
		if s.Config.SOAP.WSSecurity == nil || s.Config.SOAP.WSSecurity.Timestamp == nil || s.Config.SOAP.WSSecurity.Timestamp.TTLSeconds != 0 {
			t.Fatalf("timestamp = %+v, want an empty block", s.Config.SOAP.WSSecurity)
		}
	})
	t.Run("group off layers over a scenario default that turns it on", func(t *testing.T) {
		s := script(nil)
		scenarioDefault := &RuntimeSettingsOverride{SOAP: &dsl.SOAPConfig{WSSecurity: &dsl.SOAPWSSecurityConfig{Timestamp: &dsl.SOAPTimestampConfig{TTLSeconds: 30}}}, OverrideFields: []string{"soap.ws_security.timestamp.ttl_seconds"}}
		group := &RuntimeSettingsOverride{OverrideFields: []string{"soap.ws_security.timestamp"}}
		if err := applyRuntimeOverrides(s, mergeRuntimeSettings(scenarioDefault, group)); err != nil {
			t.Fatal(err)
		}
		if s.Config.SOAP.WSSecurity == nil || s.Config.SOAP.WSSecurity.Timestamp != nil {
			t.Fatalf("timestamp = %+v, want removed", s.Config.SOAP.WSSecurity)
		}
	})
	t.Run("path normalizes", func(t *testing.T) {
		got, err := normalizeRuntimeOverrideFields([]string{"config.soap.ws_security.timestamp"})
		if err != nil || len(got) != 1 || got[0] != "soap.ws_security.timestamp" {
			t.Fatalf("normalize = %v, %v", got, err)
		}
	})
}
