package engine

import (
	"regexp"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/dsl"
)

func TestParameterRuntime_CounterUpdateModes(t *testing.T) {
	runtime := NewParameterRuntime([]dsl.Parameter{
		{Name: "once_counter", Type: "counter", Update: "once", Start: 10, Step: 1},
		{Name: "iter_counter", Type: "counter", Update: "each_iteration", Start: 20, Step: 5},
		{Name: "occurrence_counter", Type: "counter", Update: "each_occurrence", Start: 30, Step: 2},
	}, nil, 0)
	runtime.Prime()

	if got, _ := runtime.ResolveNamed("once_counter"); got != "10" {
		t.Fatalf("once_counter initial = %q, want 10", got)
	}
	if got, _ := runtime.ResolveNamed("once_counter"); got != "10" {
		t.Fatalf("once_counter cached = %q, want 10", got)
	}

	if got, _ := runtime.ResolveNamed("iter_counter"); got != "20" {
		t.Fatalf("iter_counter initial = %q, want 20", got)
	}
	runtime.RefreshIteration()
	if got, _ := runtime.ResolveNamed("iter_counter"); got != "25" {
		t.Fatalf("iter_counter after refresh = %q, want 25", got)
	}

	if got, _ := runtime.ResolveNamed("occurrence_counter"); got != "30" {
		t.Fatalf("occurrence_counter first = %q, want 30", got)
	}
	if got, _ := runtime.ResolveNamed("occurrence_counter"); got != "32" {
		t.Fatalf("occurrence_counter second = %q, want 32", got)
	}
}

func TestParameterRuntime_SourceNativeParameters(t *testing.T) {
	runtime := NewParameterRuntime([]dsl.Parameter{
		{Name: "iteration", Type: "current_iteration", Update: "each_iteration", PadWidth: 4},
		{Name: "lr_iteration_alias", Type: "CurrentIteration", Update: "each_iteration"},
		{Name: "lg_name", Type: "host", Update: "once", Values: []string{"lg-01"}},
		{Name: "fallback_lg_name", Type: "Host", Update: "once"},
		{Name: "clock", Type: "time", Update: "each_occurrence", Format: "15:04:05", Timezone: "UTC"},
	}, nil, 0)
	runtime.now = func() time.Time {
		return time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC)
	}
	runtime.Prime()

	if got, _ := runtime.ResolveNamed("iteration"); got != "0001" {
		t.Fatalf("iteration initial = %q, want 0001", got)
	}
	runtime.RefreshIteration()
	if got, _ := runtime.ResolveNamed("iteration"); got != "0002" {
		t.Fatalf("iteration second = %q, want 0002", got)
	}
	if got, _ := runtime.ResolveNamed("lr_iteration_alias"); got != "2" {
		t.Fatalf("lr_iteration_alias after refresh = %q, want 2", got)
	}
	if got, _ := runtime.ResolveNamed("lg_name"); got != "lg-01" {
		t.Fatalf("lg_name = %q, want lg-01", got)
	}
	if got, ok := runtime.ResolveNamed("fallback_lg_name"); !ok || got == "" {
		t.Fatalf("fallback_lg_name = %q, %v; want non-empty host value", got, ok)
	}
	if got, _ := runtime.ResolveNamed("clock"); got != "05:06:07" {
		t.Fatalf("clock = %q, want 05:06:07", got)
	}
}

func TestParameterRuntime_DataSourceParameter(t *testing.T) {
	provider, err := NewDataProvider([]dsl.DataSource{{
		Name:           "users",
		Type:           "csv",
		InlineData:     "username\nalice\nbob\n",
		FirstRowHeader: true,
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	runtime := NewParameterRuntime([]dsl.Parameter{{
		Name:       "username",
		Type:       "file",
		DataSource: "users",
		Column:     "username",
		Selection:  "sequential",
		Update:     "each_iteration",
	}}, provider, 0)
	runtime.Prime()

	if got, _ := runtime.ResolveNamed("username"); got != "alice" {
		t.Fatalf("username initial = %q, want alice", got)
	}
	runtime.RefreshIteration()
	if got, _ := runtime.ResolveNamed("username"); got != "bob" {
		t.Fatalf("username second iteration = %q, want bob", got)
	}
}

func TestParameterRuntime_SourceStartRowAndVUserAllocation(t *testing.T) {
	provider, err := NewDataProvider([]dsl.DataSource{{
		Name:           "subs",
		Type:           "csv",
		InlineData:     "sub\n100\n200\n300\n400\n500\n",
		FirstRowHeader: true,
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	vuser0 := NewParameterRuntime([]dsl.Parameter{{
		Name:       "sub",
		Type:       "file",
		DataSource: "subs",
		Column:     "sub",
		Selection:  "sequential",
		Update:     "each_iteration",
		StartRow:   2,
		BlockSize:  2,
	}}, provider, 0)
	vuser0.Prime()
	if got, _ := vuser0.ResolveNamed("sub"); got != "200" {
		t.Fatalf("vuser0 initial sub = %q, want StartRow row 2", got)
	}
	vuser0.RefreshIteration()
	if got, _ := vuser0.ResolveNamed("sub"); got != "300" {
		t.Fatalf("vuser0 second sub = %q, want second row in allocated block", got)
	}

	vuser1 := NewParameterRuntime([]dsl.Parameter{{
		Name:              "sub",
		Type:              "file",
		DataSource:        "subs",
		Column:            "sub",
		Selection:         "sequential",
		Update:            "each_iteration",
		StartRow:          2,
		ValueForEachVUser: true,
		OnExhaustion:      "wrap",
	}}, provider, 1)
	vuser1.Prime()
	if got, _ := vuser1.ResolveNamed("sub"); got != "300" {
		t.Fatalf("vuser1 sub = %q, want stable value after StartRow offset", got)
	}
}

func TestParameterRuntime_BlockAllocationUsesLastRowOnVUserExhaustion(t *testing.T) {
	provider, err := NewDataProvider([]dsl.DataSource{{
		Name:           "config",
		Type:           "csv",
		InlineData:     "URL\nhttps://example.test\n",
		FirstRowHeader: true,
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	runtime := NewParameterRuntime([]dsl.Parameter{{
		Name:         "url",
		Type:         "file",
		DataSource:   "config",
		Column:       "URL",
		Selection:    "sequential",
		Update:       "each_iteration",
		OnExhaustion: "last",
		BlockSize:    1,
	}}, provider, 3)
	runtime.Prime()

	if got, ok := runtime.ResolveNamed("url"); !ok || got != "https://example.test" {
		t.Fatalf("vuser3 url = %q, %v; want final source row", got, ok)
	}
}

func TestParameterRuntime_VUserIDParameter(t *testing.T) {
	runtime := NewParameterRuntime([]dsl.Parameter{{
		Name:   "vuser",
		Type:   "vuser_id",
		Update: "once",
	}}, nil, 4)
	runtime.Prime()

	if got, _ := runtime.ResolveNamed("vuser"); got != "5" {
		t.Fatalf("vuser = %q, want 1-based VUser ID", got)
	}
}

func TestParameterRuntime_OnExhaustionLastKeepsFinalValue(t *testing.T) {
	provider, err := NewDataProvider([]dsl.DataSource{{
		Name:           "users",
		Type:           "csv",
		InlineData:     "username\nalice\nbob\n",
		FirstRowHeader: true,
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	runtime := NewParameterRuntime([]dsl.Parameter{{
		Name:         "username",
		Type:         "file",
		DataSource:   "users",
		Column:       "username",
		Selection:    "sequential",
		Update:       "each_occurrence",
		OnExhaustion: "last",
	}}, provider, 0)

	for index, want := range []string{"alice", "bob", "bob", "bob"} {
		got, ok := runtime.ResolveNamed("username")
		if !ok || got != want {
			t.Fatalf("resolve %d = %q/%v, want %q/true", index, got, ok, want)
		}
	}
}

func TestParameterRuntime_CounterOnExhaustionLastKeepsEndValue(t *testing.T) {
	runtime := NewParameterRuntime([]dsl.Parameter{{
		Name:         "account",
		Type:         "counter",
		Update:       "each_occurrence",
		Start:        7,
		End:          9,
		Step:         1,
		OnExhaustion: "last",
	}}, nil, 0)

	for index, want := range []string{"7", "8", "9", "9", "9"} {
		got, ok := runtime.ResolveNamed("account")
		if !ok || got != want {
			t.Fatalf("resolve %d = %q/%v, want %q/true", index, got, ok, want)
		}
	}
}

func TestParameterRuntime_SameLineParameterUsesReferencedRow(t *testing.T) {
	seed := int64(17)
	provider, err := NewDataProvider([]dsl.DataSource{{
		Name:           "users",
		Type:           "csv",
		InlineData:     "username,password\nalice,a-pass\nbob,b-pass\ncarol,c-pass\n",
		FirstRowHeader: true,
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	runtime := NewParameterRuntime([]dsl.Parameter{
		{
			Name:       "password",
			Type:       "file",
			DataSource: "users",
			Column:     "password",
			Selection:  "random",
			SameLineAs: "username",
			Update:     "each_iteration",
		},
		{
			Name:       "username",
			Type:       "file",
			DataSource: "users",
			Column:     "username",
			Selection:  "random",
			Update:     "each_iteration",
			Seed:       &seed,
		},
	}, provider, 0)
	runtime.Prime()

	expectedPassword := map[string]string{
		"alice": "a-pass",
		"bob":   "b-pass",
		"carol": "c-pass",
	}
	for iteration := 0; iteration < 6; iteration++ {
		username, userOK := runtime.ResolveNamed("username")
		password, passwordOK := runtime.ResolveNamed("password")
		if !userOK || !passwordOK {
			t.Fatalf("iteration %d ResolveNamed ok = %v/%v, want both true", iteration, userOK, passwordOK)
		}
		if password != expectedPassword[username] {
			t.Fatalf("iteration %d password = %q for username %q, want %q", iteration, password, username, expectedPassword[username])
		}
		runtime.RefreshIteration()
	}
}

func TestParameterRuntime_TrimsFileParameterValuesBeforeInterpolation(t *testing.T) {
	vu := &VUser{
		Variables: map[string]string{},
		Script: &dsl.Script{
			Parameters: []dsl.Parameter{{
				Name:      "url",
				Type:      "file",
				Values:    []string{"https://csi-gw-ext.att.com:443 \r\n"},
				Selection: "sequential",
				Update:    "each_iteration",
			}},
		},
	}
	vu.Parameters = NewParameterRuntime(vu.Script.Parameters, nil, 0)
	vu.Parameters.Prime()

	if got := vu.interpolate("{{var.url}}/Services/com/cingular/csi/edp/InquireSubscriberBillingAgreement.jws"); got != "https://csi-gw-ext.att.com:443/Services/com/cingular/csi/edp/InquireSubscriberBillingAgreement.jws" {
		t.Fatalf("interpolated URL = %q", got)
	}
}

func TestParameterRuntime_ResolvesParameterNamesCaseInsensitively(t *testing.T) {
	runtime := NewParameterRuntime([]dsl.Parameter{{
		Name:   "url",
		Type:   "list",
		Values: []string{"https://csi-gw-ext.att.com:443"},
	}}, nil, 0)
	runtime.Prime()

	if got, ok := runtime.ResolveNamed("URL"); !ok || got != "https://csi-gw-ext.att.com:443" {
		t.Fatalf("ResolveNamed(\"URL\") = %q, %v", got, ok)
	}
}

func TestParameterRuntime_CaseInsensitiveDuplicateFallbackIsDeterministic(t *testing.T) {
	runtime := NewParameterRuntime([]dsl.Parameter{
		{Name: "Token", Type: "list", Values: []string{"first"}},
		{Name: "token", Type: "list", Values: []string{"second"}},
	}, nil, 0)
	runtime.Prime()

	for i := 0; i < 100; i++ {
		if got, ok := runtime.ResolveNamed("TOKEN"); !ok || got != "first" {
			t.Fatalf("ResolveNamed(\"TOKEN\") iteration %d = %q, %v, want deterministic first declaration", i, got, ok)
		}
	}
	if got, ok := runtime.ResolveNamed("token"); !ok || got != "second" {
		t.Fatalf("exact ResolveNamed(\"token\") = %q, %v, want exact legacy declaration", got, ok)
	}
}

func TestVUser_Interpolate_ParametersAndFunctions(t *testing.T) {
	vu := &VUser{
		Variables: map[string]string{},
		Script: &dsl.Script{
			Parameters: []dsl.Parameter{
				{Name: "session_id", Type: "counter", Update: "once", Start: 42, Step: 1, PadWidth: 4},
				{Name: "request_id", Type: "counter", Update: "each_occurrence", Start: 100, Step: 1},
			},
		},
	}
	vu.Parameters = NewParameterRuntime(vu.Script.Parameters, nil, 0)
	vu.Parameters.Prime()

	if got := vu.interpolate("{{param.session_id}}-{{var.session_id}}"); got != "0042-0042" {
		t.Fatalf("parameter interpolation = %q, want 0042-0042", got)
	}
	if got := vu.interpolate("{{param.request_id}}/{{param.request_id}}"); got != "100/101" {
		t.Fatalf("occurrence interpolation = %q, want 100/101", got)
	}

	randomValue := vu.interpolate("{{fn.random(1,3)}}")
	if randomValue != "1" && randomValue != "2" && randomValue != "3" {
		t.Fatalf("fn.random value = %q, want 1..3", randomValue)
	}

	randomString := vu.interpolate("{{fn.random_string(12)}}")
	if len(randomString) != 12 {
		t.Fatalf("fn.random_string length = %d, want 12", len(randomString))
	}

	isoTimestamp := vu.interpolate("{{fn.timestamp.iso8601}}")
	if _, err := time.Parse(time.RFC3339, isoTimestamp); err != nil {
		t.Fatalf("fn.timestamp.iso8601 parse error: %v", err)
	}

	uuidValue := vu.interpolate("{{fn.uuid()}}")
	uuidPattern := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if !uuidPattern.MatchString(uuidValue) {
		t.Fatalf("fn.uuid() interpolation returned non-uuid value: %q", uuidValue)
	}

	fakeUUIDValue := vu.interpolate("{{fake.uuid}}")
	if !uuidPattern.MatchString(fakeUUIDValue) {
		t.Fatalf("fake.uuid interpolation returned non-uuid value: %q", fakeUUIDValue)
	}

	fakeEmailValue := vu.interpolate("{{fake.email}}")
	fakeEmailPattern := regexp.MustCompile(`^[a-z0-9]{12}@example\.test$`)
	if !fakeEmailPattern.MatchString(fakeEmailValue) {
		t.Fatalf("fake.email interpolation returned unexpected value: %q", fakeEmailValue)
	}
}

func TestJMeterFormattedTimestampMidnightAndTimezone(t *testing.T) {
	for _, tc := range []struct{ zone, want string }{{"UTC", "2026-01-01T00:00:00.123Z"}, {"America/New_York", "2025-12-31T19:00:00.123Z"}} {
		runtime := NewParameterRuntime([]dsl.Parameter{{Name: "timestamp", Type: "date_time", Update: "each_occurrence", Format: "2006-01-02T15:04:05.000Z", Timezone: tc.zone}}, nil, 0)
		current := time.Date(2026, 1, 1, 0, 0, 0, 123000000, time.UTC)
		runtime.now = func() time.Time { return current }
		if got, ok := runtime.ResolveNamed("timestamp"); !ok || got != tc.want {
			t.Fatalf("zone %s: %q %t", tc.zone, got, ok)
		}
		current = current.Add(time.Millisecond)
		if got, _ := runtime.ResolveNamed("timestamp"); got == tc.want {
			t.Fatal("each occurrence reused timestamp")
		}
	}
}

// LoadRunner's "Same line as" uses the referenced parameter's row number even
// when that parameter reads another data file.
func TestParameterRuntime_SameLineAcrossDataSourcesUsesRowNumber(t *testing.T) {
	provider, err := NewDataProvider([]dsl.DataSource{
		{Name: "accounts", Type: "csv", InlineData: "market\nm1\nm2\nm3\n", FirstRowHeader: true},
		{Name: "addresses", Type: "csv", InlineData: "zip\nz1\nz2\n", FirstRowHeader: true},
	})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}
	runtime := NewParameterRuntime([]dsl.Parameter{
		{Name: "market", Type: "file", DataSource: "accounts", Column: "market", Selection: "sequential", Update: "each_iteration"},
		{Name: "zip_wrap", Type: "file", DataSource: "addresses", Column: "zip", SameLineAs: "market", Update: "each_iteration", OnExhaustion: "wrap"},
		{Name: "zip_last", Type: "file", DataSource: "addresses", Column: "zip", SameLineAs: "market", Update: "each_iteration", OnExhaustion: "last"},
	}, provider, 0)
	runtime.Prime()
	for iteration, want := range []struct{ market, wrap, last string }{{"m1", "z1", "z1"}, {"m2", "z2", "z2"}, {"m3", "z1", "z2"}} {
		market, _ := runtime.ResolveNamed("market")
		wrapped, wrapOK := runtime.ResolveNamed("zip_wrap")
		last, lastOK := runtime.ResolveNamed("zip_last")
		if market != want.market || wrapped != want.wrap || last != want.last || !wrapOK || !lastOK {
			t.Fatalf("iteration %d = %q/%q/%q, want %+v", iteration, market, wrapped, last, want)
		}
		runtime.RefreshIteration()
	}
}

// A same-line parameter follows its master's row whatever its own update
// setting says; VuGen ignores that setting for same-line parameters.
func TestParameterRuntime_SameLineFollowsMasterUpdate(t *testing.T) {
	provider, err := NewDataProvider([]dsl.DataSource{{
		Name: "servers", Type: "csv", InlineData: "url,user\nu1,a\nu2,b\n", FirstRowHeader: true,
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}
	runtime := NewParameterRuntime([]dsl.Parameter{
		{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "each_iteration"},
		{Name: "user", Type: "file", DataSource: "servers", Column: "user", SameLineAs: "url", Update: "once"},
	}, provider, 0)
	runtime.Prime()
	for iteration, want := range []string{"a", "b"} {
		if user, _ := runtime.ResolveNamed("user"); user != want {
			t.Fatalf("iteration %d user = %q, want %q", iteration, user, want)
		}
		runtime.RefreshIteration()
	}
}

func TestParameterRuntime_SameLineFollowsMasterEachOccurrenceAndOnce(t *testing.T) {
	provider, err := NewDataProvider([]dsl.DataSource{{
		Name: "servers", Type: "csv", InlineData: "url,user,role\nu1,a,r1\nu2,b,r2\nu3,c,r3\n", FirstRowHeader: true,
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	for _, followerUpdate := range []string{"", "once", "each_iteration"} {
		t.Run("each_occurrence_follower_"+followerUpdate, func(t *testing.T) {
			runtime := NewParameterRuntime([]dsl.Parameter{
				{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "each_occurrence"},
				{Name: "user", Type: "file", DataSource: "servers", Column: "user", SameLineAs: "url", Update: followerUpdate},
			}, provider, 0)
			runtime.Prime()
			if runtime.effectiveUpdate(runtime.params["user"]) != "each_occurrence" {
				t.Fatalf("effectiveUpdate(user) = %q, want each_occurrence", runtime.effectiveUpdate(runtime.params["user"]))
			}
			for occ, want := range []struct{ url, user string }{{"u1", "a"}, {"u2", "b"}} {
				gotURL, okURL := runtime.ResolveNamed("url")
				gotUser, okUser := runtime.ResolveNamed("user")
				if !okURL || !okUser || gotURL != want.url || gotUser != want.user {
					t.Fatalf("occurrence %d = %q/%q (%v/%v), want %q/%q", occ, gotURL, gotUser, okURL, okUser, want.url, want.user)
				}
			}
			// Using 3 rows distinguishes 0 advances (u3/c) from 1 (u1/a) or 2 (u2/b) unwanted advances.
			runtime.RefreshIteration()
			gotURL, _ := runtime.ResolveNamed("url")
			gotUser, _ := runtime.ResolveNamed("user")
			if gotURL != "u3" || gotUser != "c" {
				t.Fatalf("after RefreshIteration got %q/%q, want u3/c", gotURL, gotUser)
			}
		})
	}

	for _, followerUpdate := range []string{"", "each_iteration"} {
		t.Run("once_follower_"+followerUpdate, func(t *testing.T) {
			runtime := NewParameterRuntime([]dsl.Parameter{
				{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "once"},
				{Name: "user", Type: "file", DataSource: "servers", Column: "user", SameLineAs: "url", Update: followerUpdate},
			}, provider, 0)
			runtime.Prime()
			for iter := 0; iter < 3; iter++ {
				gotURL, _ := runtime.ResolveNamed("url")
				gotUser, _ := runtime.ResolveNamed("user")
				if gotURL != "u1" || gotUser != "a" {
					t.Fatalf("iteration %d got %q/%q, want u1/a", iter, gotURL, gotUser)
				}
				runtime.RefreshIteration()
			}
		})
	}
}

func TestParameterRuntime_SameLineTransitiveChainAndCycles(t *testing.T) {
	provider, err := NewDataProvider([]dsl.DataSource{{
		Name: "servers", Type: "csv", InlineData: "url,user,role\nu1,a,r1\nu2,b,r2\nu3,c,r3\n", FirstRowHeader: true,
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	// Reverse-ordered chain [role -> user -> url] under each_iteration.
	iterRT := NewParameterRuntime([]dsl.Parameter{
		{Name: "role", Type: "file", DataSource: "servers", Column: "role", SameLineAs: "user", Update: "once"},
		{Name: "user", Type: "file", DataSource: "servers", Column: "user", SameLineAs: "url", Update: "once"},
		{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "each_iteration"},
	}, provider, 0)
	iterRT.Prime()
	for iter, want := range []struct{ url, user, role string }{{"u1", "a", "r1"}, {"u2", "b", "r2"}} {
		gotURL, _ := iterRT.ResolveNamed("url")
		gotUser, _ := iterRT.ResolveNamed("user")
		gotRole, _ := iterRT.ResolveNamed("role")
		if gotURL != want.url || gotUser != want.user || gotRole != want.role {
			t.Fatalf("each_iteration %d = %q/%q/%q, want %q/%q/%q", iter, gotURL, gotUser, gotRole, want.url, want.user, want.role)
		}
		iterRT.RefreshIteration()
	}

	// Reverse-ordered chain [role -> user -> url] under each_occurrence with runtime snapshot capture.
	occVU := runtimeTestVUser([]dsl.Parameter{
		{Name: "role", Type: "file", DataSource: "servers", Column: "role", SameLineAs: "user"},
		{Name: "user", Type: "file", DataSource: "servers", Column: "user", SameLineAs: "url"},
		{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "each_occurrence"},
	}, provider)
	occVU.Parameters.Prime()
	// Occurrence 1: resolve role BEFORE url to prove reverse resolution pulls row 0 cleanly.
	if role, ok := occVU.Parameters.ResolveNamed("role"); !ok || role != "r1" {
		t.Fatalf("occ 1 role = %q (%v), want r1/true", role, ok)
	}
	// Occurrence 2: resolve url then role without resolving user directly; snapshot must show user=b at row 2.
	if url, ok := occVU.Parameters.ResolveNamed("url"); !ok || url != "u2" {
		t.Fatalf("occ 2 url = %q (%v), want u2/true", url, ok)
	}
	if role, ok := occVU.Parameters.ResolveNamed("role"); !ok || role != "r2" {
		t.Fatalf("occ 2 role = %q (%v), want r2/true", role, ok)
	}
	snap := occVU.captureReplayRuntimeSnapshot("after_action", runtimeTestLocation())
	userParam := runtimeParameter(t, snap, "user")
	userRow := runtimeRow(t, snap, "parameter", "user")
	if runtimeValue(t, userParam.Value) != "b" || userParam.State != "observed" || userRow.RowOrdinal == nil || *userRow.RowOrdinal != 2 {
		t.Fatalf("stale intermediate observation on occ 2: param=%+v row=%+v, want b/observed/ordinal 2", userParam, userRow)
	}

	// Transitive each_occurrence chain with on_exhaustion: "empty" updates intermediate observation cleanly.
	oneRowProvider, err := NewDataProvider([]dsl.DataSource{{
		Name: "one", Type: "csv", InlineData: "url,user,role\nu1,a,r1\n", FirstRowHeader: true,
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}
	emptyVU := runtimeTestVUser([]dsl.Parameter{
		{Name: "role", Type: "file", DataSource: "one", Column: "role", SameLineAs: "user", OnExhaustion: "empty"},
		{Name: "user", Type: "file", DataSource: "one", Column: "user", SameLineAs: "url", OnExhaustion: "empty"},
		{Name: "url", Type: "file", DataSource: "one", Column: "url", Selection: "sequential", Update: "each_occurrence", OnExhaustion: "empty"},
	}, oneRowProvider)
	emptyVU.Parameters.Prime()
	if got, ok := emptyVU.Parameters.ResolveNamed("url"); !ok || got != "u1" {
		t.Fatalf("empty occ 1 url = %q (%v), want u1/true", got, ok)
	}
	if got, ok := emptyVU.Parameters.ResolveNamed("role"); !ok || got != "r1" {
		t.Fatalf("empty occ 1 role = %q (%v), want r1/true", got, ok)
	}
	if got, ok := emptyVU.Parameters.ResolveNamed("url"); !ok || got != "" {
		t.Fatalf("empty occ 2 url = %q (%v), want empty/true", got, ok)
	}
	if got, ok := emptyVU.Parameters.ResolveNamed("role"); !ok || got != "" {
		t.Fatalf("empty occ 2 role = %q (%v), want empty/true", got, ok)
	}
	emptySnap := emptyVU.captureReplayRuntimeSnapshot("after_action", runtimeTestLocation())
	emptyUserParam := runtimeParameter(t, emptySnap, "user")
	emptyUserRow := runtimeRow(t, emptySnap, "parameter", "user")
	if runtimeValue(t, emptyUserParam.Value) != "" || emptyUserRow.State != "exhausted" || emptyUserRow.RowOrdinal != nil {
		t.Fatalf("stale intermediate empty observation: param=%+v row=%+v, want \"\"/exhausted/nil", emptyUserParam, emptyUserRow)
	}

	// Transitive each_occurrence chain where intermediate fails (!genOK) clears cached/hasCached/hasRowPick
	// and marks the intermediate observation exhausted with nil RowOrdinal.
	jaggedProvider, err := NewDataProvider([]dsl.DataSource{{
		Name: "jagged", Type: "csv", InlineData: "url,user,role\nu1,a,r1\nu2,,r2\n", FirstRowHeader: true,
		ColumnRowCounts: map[string]int{"url": 2, "user": 1, "role": 2},
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}
	errVU := runtimeTestVUser([]dsl.Parameter{
		{Name: "role", Type: "file", DataSource: "jagged", Column: "role", SameLineAs: "user", OnExhaustion: "error"},
		{Name: "user", Type: "file", DataSource: "jagged", Column: "user", SameLineAs: "url", OnExhaustion: "error"},
		{Name: "url", Type: "file", DataSource: "jagged", Column: "url", Selection: "sequential", Update: "each_occurrence", OnExhaustion: "error"},
	}, jaggedProvider)
	errVU.Parameters.Prime()
	if got, ok := errVU.Parameters.ResolveNamed("url"); !ok || got != "u1" {
		t.Fatalf("jagged occ 1 url = %q (%v), want u1/true", got, ok)
	}
	if got, ok := errVU.Parameters.ResolveNamed("role"); !ok || got != "r1" {
		t.Fatalf("jagged occ 1 role = %q (%v), want r1/true", got, ok)
	}
	if got, ok := errVU.Parameters.ResolveNamed("url"); !ok || got != "u2" {
		t.Fatalf("jagged occ 2 url = %q (%v), want u2/true", got, ok)
	}
	if _, ok := errVU.Parameters.ResolveNamed("role"); ok {
		t.Fatalf("jagged occ 2 role resolved, want failure on exhausted intermediate column")
	}
	midState := errVU.Parameters.states["user"]
	if midState.hasRowPick || midState.hasCached || midState.cached != "" {
		t.Fatalf("intermediate failure left stale state: %+v", midState)
	}
	errSnap := errVU.captureReplayRuntimeSnapshot("after_action", runtimeTestLocation())
	errUserRow := runtimeRow(t, errSnap, "parameter", "user")
	if errUserRow.State != "exhausted" || errUserRow.RowOrdinal != nil {
		t.Fatalf("intermediate failure row = %+v, want exhausted/nil", errUserRow)
	}

	// Self-cycle, 2-cycle, rho-cycle, mixed-case/padded ref, and dangling reference terminate cleanly.
	edgeRT := NewParameterRuntime([]dsl.Parameter{
		{Name: "self", Type: "file", DataSource: "servers", Column: "url", SameLineAs: " self ", Update: "once"},
		{Name: "a", Type: "file", DataSource: "servers", Column: "url", SameLineAs: "b", Update: "once"},
		{Name: "b", Type: "file", DataSource: "servers", Column: "user", SameLineAs: "a", Update: "each_iteration"},
		{Name: "r0", Type: "file", DataSource: "servers", Column: "url", SameLineAs: " R1 ", Update: "each_occurrence"},
		{Name: "r1", Type: "file", DataSource: "servers", Column: "user", SameLineAs: "r2", Update: "once"},
		{Name: "r2", Type: "file", DataSource: "servers", Column: "role", SameLineAs: "r1", Update: "once"},
		{Name: "dangling", Type: "file", DataSource: "servers", Column: "role", SameLineAs: "missing", Update: "once"},
	}, provider, 0)
	for name, want := range map[string]string{"self": "once", "a": "once", "r0": "each_occurrence", "dangling": "once"} {
		if got := edgeRT.effectiveUpdate(edgeRT.params[name]); got != want {
			t.Fatalf("effectiveUpdate(%s) = %q, want %q", name, got, want)
		}
	}
	edgeRT.Prime()
	edgeRT.RefreshIteration()
	for _, name := range []string{"self", "a", "r0", "dangling"} {
		if _, ok := edgeRT.ResolveNamed(name); ok {
			t.Fatalf("expected %s to remain unresolved", name)
		}
	}

	// primeExcluding(skip) must not pull a skipped master through a 3-hop chain of unskipped followers.
	skipRT := NewParameterRuntime([]dsl.Parameter{
		{Name: "master", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "each_iteration"},
		{Name: "mid", Type: "file", DataSource: "servers", Column: "user", SameLineAs: "master", Update: "each_iteration"},
		{Name: "follower", Type: "file", DataSource: "servers", Column: "role", SameLineAs: "mid", Update: "each_iteration"},
	}, provider, 0)
	skipRT.primeExcluding(map[string]bool{"master": true})
	if skipRT.states["master"].hasRowPick || skipRT.states["master"].nextIndex != 0 || skipRT.states["follower"].hasRowPick {
		t.Fatalf("primeExcluding refreshed skipped master chain: master=%+v follower=%+v", skipRT.states["master"], skipRT.states["follower"])
	}
}

func TestJavaVuserSnapshotAndAllocationRespectSameLineMasterUpdate(t *testing.T) {
	provider, err := NewDataProvider([]dsl.DataSource{{
		Name: "servers", Type: "csv", InlineData: "url,user\nu1,a\nu2,b\nu3,c\nu4,d\n", FirstRowHeader: true,
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	// Reverse-order [user -> url] under each_occurrence: init consumes 0 rows, action gets matching u1/a,
	// and overriding url prevents advancing url indirectly via user.
	vu := &VUser{
		Variables: map[string]string{},
		Script: &dsl.Script{
			Parameters: []dsl.Parameter{
				{Name: "user", Type: "file", DataSource: "servers", Column: "user", SameLineAs: "url"},
				{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "each_occurrence"},
			},
		},
	}
	vu.Parameters = NewParameterRuntime(vu.Script.Parameters, provider, 0)
	vu.Parameters.Prime()
	if initSnap := vu.javaVuserRuntimeParameterSnapshot("vuser_init", nil); len(initSnap) != 0 {
		t.Fatalf("init snapshot consumed each_occurrence params: %#v", initSnap)
	}
	actionSnap := vu.javaVuserRuntimeParameterSnapshot("action", nil)
	if actionSnap["url"] != "u1" || actionSnap["user"] != "a" {
		t.Fatalf("action snapshot = %#v, want url=u1 user=a", actionSnap)
	}
	overriddenSnap := vu.javaVuserRuntimeParameterSnapshot("action", map[string]any{"url": "custom"})
	if _, leaked := overriddenSnap["user"]; leaked || vu.Parameters.states["url"].lastIndex != 0 {
		t.Fatalf("overridden master advanced via follower: snap=%#v lastIndex=%d", overriddenSnap, vu.Parameters.states["url"].lastIndex)
	}

	// Fresh un-primed VUser: overriding an each_occurrence master prevents advancing it at all.
	freshVU := &VUser{
		Variables: map[string]string{},
		Script: &dsl.Script{
			Parameters: []dsl.Parameter{
				{Name: "user", Type: "file", DataSource: "servers", Column: "user", SameLineAs: "url"},
				{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "each_occurrence"},
			},
		},
	}
	freshVU.Parameters = NewParameterRuntime(freshVU.Script.Parameters, provider, 0)
	freshVU.Parameters.Prime()
	freshOverridden := freshVU.javaVuserRuntimeParameterSnapshot("action", map[string]any{"url": "custom"})
	if _, leaked := freshOverridden["user"]; leaked || freshVU.Parameters.states["url"].hasRowPick || freshVU.Parameters.states["url"].nextIndex != 0 {
		t.Fatalf("fresh overridden master advanced via follower: snap=%#v url=%+v", freshOverridden, freshVU.Parameters.states["url"])
	}

	// CompileParameterAllocation follows root master update (each_iteration -> BlockSize=2, not 1 from stale "once").
	compiled, _, err := CompileParameterAllocation([]dsl.Parameter{
		{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "each_iteration"},
		{Name: "user", Type: "file", DataSource: "servers", Column: "user", Selection: "unique", AutoAllocate: true, SameLineAs: "url", Update: "once"},
	}, provider, ParameterAllocation{Population: 2, Offset: 0, Iterations: 2})
	if err != nil {
		t.Fatalf("CompileParameterAllocation: %v", err)
	}
	if compiled[1].BlockSize != 2 {
		t.Fatalf("compiled follower BlockSize = %d, want 2 (from master each_iteration)", compiled[1].BlockSize)
	}

	// CompileParameterAllocation rejects auto_allocate without explicit block_size when following an each_occurrence master.
	if _, _, err := CompileParameterAllocation([]dsl.Parameter{
		{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "each_occurrence"},
		{Name: "user", Type: "file", DataSource: "servers", Column: "user", Selection: "unique", AutoAllocate: true, SameLineAs: "url", Update: "once"},
	}, provider, ParameterAllocation{Population: 2, Offset: 0, Iterations: 2}); err == nil {
		t.Fatalf("expected CompileParameterAllocation to reject auto_allocate follower of each_occurrence master")
	}

	// ValidateParameterAllocationTopology rejects parallel branches when follower follows an each_occurrence master.
	script := &dsl.Script{
		Parameters: []dsl.Parameter{
			{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "each_occurrence"},
			{Name: "user", Type: "file", DataSource: "servers", Column: "user", Selection: "unique", BlockSize: 2, SameLineAs: "url", Update: "each_iteration"},
		},
		Actions: []dsl.Action{{
			Name: "Par",
			Type: "control_parallel",
			Control: &dsl.ControlFlow{
				Branches: []dsl.ParallelBranch{
					{Name: "B1", Steps: []dsl.Action{{Name: "S1", Type: "request", Method: "GET", Target: "/{{param.user}}"}}},
				},
			},
		}},
	}
	if err := ValidateParameterAllocationTopology(script); err == nil {
		t.Fatalf("expected ValidateParameterAllocationTopology to reject each_occurrence follower in parallel branch")
	}

	// ValidateParameterAllocationTopology allows stale each_occurrence follower when root master is once.
	onceScript := &dsl.Script{
		Parameters: []dsl.Parameter{
			{Name: "url", Type: "file", DataSource: "servers", Column: "url", Selection: "sequential", Update: "once"},
			{Name: "user", Type: "file", DataSource: "servers", Column: "user", Selection: "unique", BlockSize: 2, SameLineAs: "url", Update: "each_occurrence"},
		},
		Actions: script.Actions,
	}
	if err := ValidateParameterAllocationTopology(onceScript); err != nil {
		t.Fatalf("expected ValidateParameterAllocationTopology to allow stale each_occurrence follower of once master, got %v", err)
	}
}

func TestFormatNumericValuePadsWithFirstCharacter(t *testing.T) {
	cases := []struct {
		name  string
		value int
		param dsl.Parameter
		want  string
	}{
		{name: "default zero pad", value: 7, param: dsl.Parameter{PadWidth: 3, PadChar: ""}, want: "007"},
		{name: "ascii pad", value: 7, param: dsl.Parameter{PadWidth: 3, PadChar: "x"}, want: "xx7"},
		{name: "multibyte utf8 rune pad e-acute", value: 7, param: dsl.Parameter{PadWidth: 3, PadChar: "é"}, want: "éé7"},
		{name: "multibyte utf8 rune pad middot", value: 7, param: dsl.Parameter{PadWidth: 4, PadChar: "·"}, want: "···7"},
		{name: "multi-char pad uses first rune", value: 7, param: dsl.Parameter{PadWidth: 3, PadChar: "ab"}, want: "aa7"},
		{name: "longer than width", value: 1234, param: dsl.Parameter{PadWidth: 3, PadChar: "0"}, want: "1234"},
		{name: "zero pad width", value: 7, param: dsl.Parameter{PadWidth: 0, PadChar: "x"}, want: "7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatNumericValue(tc.value, tc.param); got != tc.want {
				t.Fatalf("formatNumericValue(%d, %+v) = %q, want %q", tc.value, tc.param, got, tc.want)
			}
		})
	}
}

func TestParameterRuntime_VUserIDUsesDenseOrdinalAndPadding(t *testing.T) {
	cases := []struct {
		name       string
		vuserID    int
		allocation *ParameterAllocation
		padWidth   int
		padChar    string
		want       string
	}{
		{name: "no allocation fallback", vuserID: 4, want: "5"},
		{name: "dense allocation overrides sparse transport id", vuserID: 2147483650, allocation: &ParameterAllocation{Population: 100, Offset: 7}, want: "8"},
		{name: "default zero padding", vuserID: 0, padWidth: 4, want: "0001"},
		{name: "custom pad char with offset", vuserID: 9, allocation: &ParameterAllocation{Population: 100, Offset: 11}, padWidth: 3, padChar: "x", want: "x12"},
		{name: "negative lifecycle fallback clamps to 1", vuserID: -1, allocation: &ParameterAllocation{Population: 100, Offset: 0}, want: "1"},
		{name: "multibyte rune pad char", vuserID: 0, allocation: &ParameterAllocation{Population: 100, Offset: 0}, padWidth: 3, padChar: "é", want: "éé1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runtime := NewParameterRuntime([]dsl.Parameter{{
				Name:     "vu",
				Type:     "vuser_id",
				Update:   "once",
				PadWidth: tc.padWidth,
				PadChar:  tc.padChar,
			}}, nil, tc.vuserID)
			runtime.allocation = tc.allocation
			runtime.Prime()
			if got, ok := runtime.ResolveNamed("vu"); !ok || got != tc.want {
				t.Fatalf("ResolveNamed(vu) = %q (%v), want %q", got, ok, tc.want)
			}
		})
	}
}

func TestParameterRuntime_JaggedMergedColumnsKeepIndependentRowCounts(t *testing.T) {
	seed := int64(42)
	provider, err := NewDataProvider([]dsl.DataSource{{
		Name:           "merged_parameters",
		Type:           "csv",
		FirstRowHeader: true,
		InlineData:     "username,region,empty_col\nalice,US,\nbob,CA,\ncarol,,\ndave,,\n",
		ColumnRowCounts: map[string]int{
			"username":  4,
			"region":    2,
			"empty_col": 0,
		},
	}})
	if err != nil {
		t.Fatalf("NewDataProvider: %v", err)
	}

	runtime := NewParameterRuntime([]dsl.Parameter{
		{Name: "username", Type: "file", DataSource: "merged_parameters", Column: "username", Selection: "sequential", Update: "each_iteration"},
		{Name: "region_wrap", Type: "file", DataSource: "merged_parameters", Column: "region", Selection: "sequential", Update: "each_iteration", OnExhaustion: "wrap"},
		{Name: "region_last", Type: "file", DataSource: "merged_parameters", Column: "region", Selection: "sequential", Update: "each_iteration", OnExhaustion: "last"},
		{Name: "region_same_wrap", Type: "file", DataSource: "merged_parameters", Column: "region", SameLineAs: "username", Update: "each_iteration", OnExhaustion: "wrap"},
		{Name: "region_same_last", Type: "file", DataSource: "merged_parameters", Column: "region", SameLineAs: "username", Update: "each_iteration", OnExhaustion: "last"},
		{Name: "region_random", Type: "file", DataSource: "merged_parameters", Column: "region", Selection: "random", Update: "each_occurrence", Seed: &seed},
		{Name: "empty_param", Type: "file", DataSource: "merged_parameters", Column: "empty_col", Selection: "sequential", Update: "each_iteration"},
	}, provider, 0)
	runtime.Prime()

	wantIterations := []struct {
		user     string
		wrap     string
		last     string
		sameWrap string
		sameLast string
	}{
		{"alice", "US", "US", "US", "US"},
		{"bob", "CA", "CA", "CA", "CA"},
		{"carol", "US", "CA", "US", "CA"},
		{"dave", "CA", "CA", "CA", "CA"},
	}

	for iter, want := range wantIterations {
		if iter > 0 {
			runtime.RefreshIteration()
		}
		if got, ok := runtime.ResolveNamed("username"); !ok || got != want.user {
			t.Fatalf("iter %d username = %q (%v), want %q", iter+1, got, ok, want.user)
		}
		if got, ok := runtime.ResolveNamed("region_wrap"); !ok || got != want.wrap {
			t.Fatalf("iter %d region_wrap = %q (%v), want %q", iter+1, got, ok, want.wrap)
		}
		if got, ok := runtime.ResolveNamed("region_last"); !ok || got != want.last {
			t.Fatalf("iter %d region_last = %q (%v), want %q", iter+1, got, ok, want.last)
		}
		if got, ok := runtime.ResolveNamed("region_same_wrap"); !ok || got != want.sameWrap {
			t.Fatalf("iter %d region_same_wrap = %q (%v), want %q", iter+1, got, ok, want.sameWrap)
		}
		if got, ok := runtime.ResolveNamed("region_same_last"); !ok || got != want.sameLast {
			t.Fatalf("iter %d region_same_last = %q (%v), want %q", iter+1, got, ok, want.sameLast)
		}
	}

	for draw := 0; draw < 20; draw++ {
		got, ok := runtime.ResolveNamed("region_random")
		if !ok || (got != "US" && got != "CA") {
			t.Fatalf("draw %d region_random = %q (%v), want US or CA (never empty padding)", draw, got, ok)
		}
	}

	if got, ok := runtime.ResolveNamed("empty_param"); ok || got != "" {
		t.Fatalf("empty_param = %q (%v), want unresolved", got, ok)
	}

	emptyPolicyRuntime := NewParameterRuntime([]dsl.Parameter{
		{Name: "username", Type: "file", DataSource: "merged_parameters", Column: "username", Selection: "sequential", Update: "each_iteration"},
		{Name: "empty_allowed", Type: "file", DataSource: "merged_parameters", Column: "empty_col", Selection: "sequential", Update: "each_iteration", OnExhaustion: "empty"},
		{Name: "empty_same_line", Type: "file", DataSource: "merged_parameters", Column: "empty_col", SameLineAs: "username", Update: "each_iteration", OnExhaustion: "empty"},
		{Name: "chained_empty_same_line", Type: "file", DataSource: "merged_parameters", Column: "region", SameLineAs: "empty_same_line", Update: "each_iteration", OnExhaustion: "empty"},
		{Name: "region_empty_leader", Type: "file", DataSource: "merged_parameters", Column: "region", Selection: "sequential", Update: "each_iteration", OnExhaustion: "empty"},
		{Name: "region_empty_follower", Type: "file", DataSource: "merged_parameters", Column: "username", SameLineAs: "region_empty_leader", Update: "each_iteration", OnExhaustion: "empty"},
		{Name: "past_end_empty", Type: "file", DataSource: "merged_parameters", Column: "region", Selection: "sequential", StartRow: 5, Update: "each_iteration", OnExhaustion: "empty"},
		{Name: "missing_col_empty", Type: "file", DataSource: "merged_parameters", Column: "no_such_col", Selection: "sequential", Update: "each_iteration", OnExhaustion: "empty"},
	}, provider, 0)
	emptyPolicyRuntime.Prime()
	if got, ok := emptyPolicyRuntime.ResolveNamed("empty_allowed"); !ok || got != "" {
		t.Fatalf("empty_allowed = %q (%v), want \"\"/true", got, ok)
	}
	if got, ok := emptyPolicyRuntime.ResolveNamed("empty_same_line"); !ok || got != "" {
		t.Fatalf("empty_same_line = %q (%v), want \"\"/true", got, ok)
	}
	if got, ok := emptyPolicyRuntime.ResolveNamed("chained_empty_same_line"); !ok || got != "" {
		t.Fatalf("chained_empty_same_line = %q (%v), want \"\"/true", got, ok)
	}
	if got, ok := emptyPolicyRuntime.ResolveNamed("past_end_empty"); !ok || got != "" {
		t.Fatalf("past_end_empty = %q (%v), want \"\"/true", got, ok)
	}
	if got, ok := emptyPolicyRuntime.ResolveNamed("missing_col_empty"); ok || got != "" {
		t.Fatalf("missing_col_empty = %q (%v), want unresolved for nonexistent column", got, ok)
	}
	// Advance region_empty_leader past its 2 rows (iter 1 -> US/alice, iter 2 -> CA/bob, iter 3 -> ""/"").
	emptyPolicyRuntime.RefreshIteration()
	emptyPolicyRuntime.RefreshIteration()
	if got, ok := emptyPolicyRuntime.ResolveNamed("region_empty_leader"); !ok || got != "" {
		t.Fatalf("iter 3 region_empty_leader = %q (%v), want \"\"/true", got, ok)
	}
	if got, ok := emptyPolicyRuntime.ResolveNamed("region_empty_follower"); !ok || got != "" {
		t.Fatalf("iter 3 region_empty_follower = %q (%v), want \"\"/true", got, ok)
	}

	// Multi-column same_line_as across jagged columns (4, 2, 0 rows) under wrap/last/empty,
	// plus unique+random+block_size allocation respecting column_row_counts.
	multiSameLine := NewParameterRuntime([]dsl.Parameter{
		{Name: "leader_user", Type: "file", DataSource: "merged_parameters", Column: "username", Selection: "sequential", Update: "each_iteration"},
		{Name: "wrap_region", Type: "file", DataSource: "merged_parameters", Column: "region", SameLineAs: "leader_user", Update: "each_iteration", OnExhaustion: "wrap"},
		{Name: "last_region", Type: "file", DataSource: "merged_parameters", Column: "region", SameLineAs: "leader_user", Update: "each_iteration", OnExhaustion: "last"},
	}, provider, 0)
	multiSameLine.Prime()            // iter 1: row 0 -> alice, US, US
	multiSameLine.RefreshIteration() // iter 2: row 1 -> bob, CA, CA
	multiSameLine.RefreshIteration() // iter 3: row 2 -> carol, wrap->US, last->CA
	if u, _ := multiSameLine.ResolveNamed("leader_user"); u != "carol" {
		t.Fatalf("iter 3 leader_user = %q, want carol", u)
	}
	if wr, ok := multiSameLine.ResolveNamed("wrap_region"); !ok || wr != "US" {
		t.Fatalf("iter 3 wrap_region = %q (%v), want US/true", wr, ok)
	}
	if lr, ok := multiSameLine.ResolveNamed("last_region"); !ok || lr != "CA" {
		t.Fatalf("iter 3 last_region = %q (%v), want CA/true", lr, ok)
	}

	allocSeed := int64(42)
	allocParams := []dsl.Parameter{
		{Name: "uniq_user", Type: "file", DataSource: "merged_parameters", Column: "username", Selection: "unique", BlockSize: 2, Update: "each_iteration", Seed: &allocSeed},
	}
	allocCfg := ParameterAllocation{Population: 2, Iterations: 2}
	if _, _, err := CompileParameterAllocation(allocParams, provider, allocCfg); err != nil {
		t.Fatalf("CompileParameterAllocation jagged block_size=2: %v", err)
	}
	seenUsers := map[string]struct{}{}
	for ordinal := 0; ordinal < 2; ordinal++ {
		vuserAlloc := ParameterAllocation{Population: 2, Offset: ordinal, Iterations: 2}
		rt, err := newAllocatedParameterRuntime(allocParams, provider, ordinal, vuserAlloc)
		if err != nil {
			t.Fatalf("newAllocatedParameterRuntime ordinal %d: %v", ordinal, err)
		}
		rt.Prime()
		firstVal, ok := rt.ResolveNamed("uniq_user")
		if !ok || firstVal == "" {
			t.Fatalf("ordinal %d iter 1 uniq_user = %q (%v)", ordinal, firstVal, ok)
		}
		seenUsers[firstVal] = struct{}{}
		rt.RefreshIteration()
		secondVal, ok := rt.ResolveNamed("uniq_user")
		if !ok || secondVal == "" || secondVal == firstVal {
			t.Fatalf("ordinal %d iter 2 uniq_user = %q (%v), first=%q", ordinal, secondVal, ok, firstVal)
		}
		seenUsers[secondVal] = struct{}{}
	}
	if len(seenUsers) != 4 {
		t.Fatalf("unique jagged block allocation covered %d distinct users (%#v), want all 4", len(seenUsers), seenUsers)
	}
}
