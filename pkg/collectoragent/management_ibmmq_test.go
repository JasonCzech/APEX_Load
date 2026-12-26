package collectoragent

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/analysis"
)

// ibmMQFixture is an mqweb server's MQSC resource. answer gives the parameters
// of a DISPLAY, or a reason code.
type ibmMQFixture struct {
	server *httptest.Server
	ca     string
	conns  atomic.Int32
	status int
	calls  []string
	answer func(qualifier, queue string) (string, int)
	// refuse is the HTTP status one request gets instead of an answer, 0 for none.
	refuse func(manager, qualifier, queue string) int
}

func newIBMMQFixture(t *testing.T) *ibmMQFixture {
	t.Helper()
	f := &ibmMQFixture{answer: func(qualifier, queue string) (string, int) {
		if qualifier == "qstatus" {
			return `"type":"QUEUE","msgage":12`, 0
		}
		return `"type":"QLOCAL","curdepth":42,"maxdepth":5000`, 0
	}}
	f.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		var command struct {
			Type, Command, Qualifier, Name string
			ResponseParameters             []string
		}
		body, _ := io.ReadAll(r.Body)
		manager := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/ibmmq/rest/v2/admin/action/qmgr/"), "/mqsc")
		if r.Method != http.MethodPost || r.URL.Path != "/ibmmq/rest/v2/admin/action/qmgr/"+manager+"/mqsc" || manager != "QM1" && manager != "QM2" || user != "reader" || password != "fixture-only" || r.Header.Get("ibm-mq-rest-csrf-token") == "" ||
			json.Unmarshal(body, &command) != nil || command.Type != "runCommandJSON" || command.Command != "display" {
			t.Errorf("unexpected request %s %s %s", r.Method, r.URL.Path, body)
			w.WriteHeader(400)
			return
		}
		f.calls = append(f.calls, command.Qualifier+" "+command.Name)
		status := f.status
		if status == 0 && f.refuse != nil {
			status = f.refuse(manager, command.Qualifier, command.Name)
		}
		if status != 0 {
			w.Header().Set("Location", "https://elsewhere.example.test/")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":[{"message":"host-secret"}]}`)
			return
		}
		parameters, code := f.answer(command.Qualifier, command.Name)
		if code != 0 {
			fmt.Fprintf(w, `{"commandResponse":[{"completionCode":2,"reasonCode":%d,"message":["AMQ8147E: not found"]}],"overallCompletionCode":2,"overallReasonCode":3008}`, code)
			return
		}
		fmt.Fprintf(w, `{"commandResponse":[{"completionCode":0,"reasonCode":0,"parameters":{"queue":%q,%s}}],"overallCompletionCode":0,"overallReasonCode":0}`, command.Name, parameters)
	}))
	f.server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			f.conns.Add(1)
		}
	}
	f.server.StartTLS()
	t.Cleanup(f.server.Close)
	f.ca = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(f.ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *ibmMQFixture) target(queues ...string) ManagementTarget {
	address := f.server.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(address)
	target := ManagementTarget{Scope: analysis.ManagementScope{Version: 1, Kind: analysis.ManagementKindIBMMQ, Provider: "mq.example.com"}, Identity: analysis.ManagementIdentity{Mode: "basic", Principal: "reader", PolicyRevision: "policy-v1", CredentialRef: "mq-reader", CredentialVersion: "v1"},
		Endpoints: []string{"https://mq.example.com:" + port}, TLSCAFile: f.ca, IBMMQ: &IBMMQManagementSettings{Profile: "mqweb_v2", DialAddress: address}}
	for _, queue := range queues {
		manager, name, named := strings.Cut(queue, "|")
		if !named {
			manager, name = "QM1", queue
		}
		target.Scope.Entities = append(target.Scope.Entities, analysis.ManagementEntity{IBMMQ: &analysis.IBMMQManagementEntity{QueueManager: manager, Queue: name}})
	}
	return target
}

func (f *ibmMQFixture) poll(t *testing.T, ctx context.Context, sequence string, queues ...string) (*analysis.MessagingManagementSnapshot, *managementObservation, error) {
	t.Helper()
	target := f.target(queues...)
	observer := ibmMQManagementObserver{}
	if err := observer.prepareTarget(&target); err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	grant := managementTestGrant("instance")
	grant.Pack, grant.PollSequence = ibmMQPack, sequence
	grant.ScopeHash, _ = target.Scope.Hash()
	grant.IdentityHash, _ = target.Identity.Fingerprint()
	poll := newManagementObservation(target, grant, ManagementCredentials{Version: 2, Purpose: ManagementCredentialPurpose, Mode: "basic", Basic: &ManagementBasicCredentials{Username: "reader", Password: "fixture-only"}})
	snapshot, err := observer.observe(ctx, poll)
	done := make(chan struct{})
	go func() { poll.finish(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the poll's socket was not closed")
	}
	return snapshot, poll, err
}

func integerText(v analysis.ManagementInteger) string {
	if v.Value != nil {
		return *v.Value
	}
	return v.State
}

func TestIBMMQManagementReadsDepthBoundAndAge(t *testing.T) {
	f := newIBMMQFixture(t)
	f.answer = func(qualifier, queue string) (string, int) {
		switch {
		case queue == "GONE":
			return "", 2085
		case queue == "HIDDEN":
			return "", 2035
		case qualifier == "qstatus" && queue == "UNMONITORED":
			return `"msgage":" "`, 0
		case qualifier == "qstatus":
			return `"msgage":"0"`, 0
		}
		return `"curdepth":"42","maxdepth":5000`, 0
	}
	s, poll, err := f.poll(t, context.Background(), "3", "ORDERS.IN", "UNMONITORED", "GONE", "HIDDEN")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range s.Rows {
		q := row.IBMMQQueue
		got = append(got, strings.Join([]string{row.Entity.IBMMQ.Queue, row.State, integerText(q.Depth), integerText(q.MaxDepth), integerText(q.OldestMessageAgeSeconds)}, " "))
	}
	if want := "ORDERS.IN observed 42 5000 0|UNMONITORED observed 42 5000 unsupported|GONE missing missing missing missing|HIDDEN permission permission permission permission"; strings.Join(got, "|") != want {
		t.Fatalf("%q", got)
	}
	if requests, _ := poll.counts(); requests != 6 || f.conns.Load() != 1 || !s.Incomplete || s.InventoryComplete {
		t.Fatalf("%d requests, %d connections, %+v", requests, f.conns.Load(), s)
	}
	encoded, err := analysis.EncodeMessagingManagement(s)
	if err != nil {
		t.Fatal(err)
	}
	if decoded, err := analysis.DecodeMessagingManagement(encoded); err != nil || decoded.Validate() != nil || !strings.Contains(string(encoded), `"value":"42"`) || strings.Contains(string(encoded), "AMQ8147E") {
		t.Fatal(string(encoded), err)
	}
	// Queue monitoring being off is no gap in the poll.
	if s, _, err = f.poll(t, context.Background(), "1", "UNMONITORED"); err != nil || s.Incomplete || !s.InventoryComplete {
		t.Fatalf("%+v %v", s, err)
	}
}

// A refused sign-in is not tried once per queue, a redirect is not followed,
// and the server's text is not kept.
func TestIBMMQManagementStopsAtServerFailures(t *testing.T) {
	for status, state := range map[int]string{401: analysis.ManagementStatePermission, 302: analysis.ManagementStatePermission, 500: analysis.ManagementStateInvalid, 429: analysis.ManagementStateThrottled} {
		f := newIBMMQFixture(t)
		f.status = status
		s, _, err := f.poll(t, context.Background(), "1", "A", "B", "C")
		if err != nil || len(f.calls) != 1 || s.Rows[0].State != state || s.Rows[2].State != state || !s.Incomplete {
			t.Errorf("%d: %v %v %+v", status, err, f.calls, s)
			continue
		}
		if body, _ := analysis.EncodeMessagingManagement(s); strings.Contains(string(body), "host-secret") {
			t.Errorf("%d: %s", status, body)
		}
	}
	f := newIBMMQFixture(t)
	for name, parameters := range map[string]string{"another queue": `"queue":"OTHER","curdepth":1`, "no depth": `"maxdepth":5000`} {
		f.answer = func(string, string) (string, int) { return parameters, 0 }
		if s, _, err := f.poll(t, context.Background(), "1", "A"); err != nil || s.Rows[0].State != analysis.ManagementStateInvalid {
			t.Errorf("%s: %+v %v", name, s, err)
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if s, _, err := f.poll(t, cancelled, "1", "A"); err == nil {
		t.Errorf("a cancelled poll published %+v", s)
	}
}

// A queue manager that is down says nothing of another one, and a queue whose
// status could not be read keeps the depth that was.
func TestIBMMQManagementKeepsWhatWasRead(t *testing.T) {
	states := func(s *analysis.MessagingManagementSnapshot) string {
		var out []string
		for _, row := range s.Rows {
			out = append(out, strings.Join([]string{row.Entity.IBMMQ.QueueManager, row.State, integerText(row.IBMMQQueue.Depth), integerText(row.IBMMQQueue.OldestMessageAgeSeconds)}, " "))
		}
		return strings.Join(out, "|")
	}
	for _, status := range []int{503, 404} {
		f := newIBMMQFixture(t)
		f.refuse = func(manager, _, _ string) int {
			if manager == "QM1" {
				return status
			}
			return 0
		}
		s, _, err := f.poll(t, context.Background(), "4", "QM1|A", "QM1|B", "QM2|C", "QM2|D")
		if err != nil {
			t.Fatal(err)
		}
		if got := states(s); got != "QM1 missing missing missing|QM1 missing missing missing|QM2 observed 42 12|QM2 observed 42 12" || !s.Incomplete || len(f.calls) != 5 {
			t.Errorf("%d: %s after %v", status, got, f.calls)
		}
	}
	f := newIBMMQFixture(t)
	for status, state := range map[int]string{403: analysis.ManagementStatePermission, 503: analysis.ManagementStateMissing, 500: analysis.ManagementStateInvalid} {
		f.refuse = func(_, qualifier, _ string) int {
			if qualifier == "qstatus" {
				return status
			}
			return 0
		}
		s, _, err := f.poll(t, context.Background(), "2", "A", "B")
		if err != nil {
			t.Fatal(err)
		}
		if got := states(s); !strings.Contains(got, "QM1 observed 42 "+state) || !strings.Contains(got, "QM1 "+state+" "+state) || !s.Incomplete || len(f.calls) != 2 {
			t.Errorf("%d: %s after %v", status, got, f.calls)
		}
		if body, err := analysis.EncodeMessagingManagement(s); err != nil {
			t.Errorf("%d: %s %v", status, body, err)
		}
	}
}

func TestIBMMQManagementShortPollsReachEveryQueue(t *testing.T) {
	f := newIBMMQFixture(t)
	first := map[string]bool{}
	for sequence := 1; sequence <= 8; sequence++ {
		if _, _, err := f.poll(t, context.Background(), fmt.Sprint(sequence), "A", "B", "C", "D"); err != nil {
			t.Fatal(err)
		}
		first[f.calls[0]] = true
	}
	if len(first) != 4 {
		t.Fatalf("polls start only at %v", first)
	}
	for n := 1; n <= 100; n++ {
		starts := map[int]bool{}
		for sequence := range n {
			starts[ibmMQFirstQueue(int64(sequence), n)] = true
		}
		if len(starts) != n {
			t.Errorf("polls of %d queues start at %d of them", n, len(starts))
		}
	}
	short, cancel := context.WithTimeout(context.Background(), 1900*time.Millisecond)
	defer cancel()
	if s, _, err := f.poll(t, short, "1", "A"); err != nil || s.Rows[0].State != analysis.ManagementStateBudget || len(f.calls) != 0 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestIBMMQManagementConfigRejectsUnsafeTargets(t *testing.T) {
	f := newIBMMQFixture(t)
	for name, change := range map[string]func(*ManagementTarget){
		"generic queue":   func(t *ManagementTarget) { t.Scope.Entities[0].IBMMQ.Queue = "ORDERS.*" },
		"injected queue":  func(t *ManagementTarget) { t.Scope.Entities[0].IBMMQ.Queue = "A) CLEAR" },
		"long name":       func(t *ManagementTarget) { t.Scope.Entities[0].IBMMQ.Queue = strings.Repeat("Q", 49) },
		"wrong host":      func(t *ManagementTarget) { t.Scope.Provider = "other.example.com" },
		"plain HTTP":      func(t *ManagementTarget) { t.Endpoints[0] = strings.Replace(t.Endpoints[0], "https", "http", 1) },
		"looked up route": func(t *ManagementTarget) { t.IBMMQ.DialAddress = "mq.example.com:9443" },
		"another port":    func(t *ManagementTarget) { t.IBMMQ.DialAddress = "127.0.0.1:1" },
		"no trust":        func(t *ManagementTarget) { t.TLSCAFile = "" },
		"anonymous":       func(t *ManagementTarget) { t.Identity.Mode = "anonymous" },
		"no secret":       func(t *ManagementTarget) { t.Identity.CredentialRef, t.Identity.CredentialVersion = "", "" },
		"too fast":        func(t *ManagementTarget) { t.MinIntervalSeconds = 10 },
		"no profile":      func(t *ManagementTarget) { t.IBMMQ.Profile = "" },
		"mixed":           func(t *ManagementTarget) { t.Kafka = &KafkaManagementSettings{} },
		"101 queues": func(t *ManagementTarget) {
			for i := range 100 {
				t.Scope.Entities = append(t.Scope.Entities, analysis.ManagementEntity{IBMMQ: &analysis.IBMMQManagementEntity{QueueManager: "QM1", Queue: fmt.Sprint("Q", i)}})
			}
		},
	} {
		target := f.target("ORDERS.IN")
		change(&target)
		if (ibmMQManagementObserver{}).prepareTarget(&target) == nil {
			t.Errorf("%s: approved", name)
		}
	}
	// An approval is of the target it was made for.
	target := f.target("ORDERS.IN")
	if err := (ibmMQManagementObserver{}).prepareTarget(&target); err != nil {
		t.Fatal(err)
	}
	clone := target.clone()
	if err := (ibmMQManagementObserver{}).validateTarget(&clone); err != nil {
		t.Fatal(err)
	}
	clone.Scope.Entities[0].IBMMQ.Queue = "PAYROLL"
	if (ibmMQManagementObserver{}).validateTarget(&clone) == nil || target.Scope.Entities[0].IBMMQ.Queue != "ORDERS.IN" {
		t.Fatal("a changed target kept its approval")
	}
	if f.conns.Load() != 0 {
		t.Fatal("configuration contacted the server")
	}
}
