package appium

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/protocol"
)

// A failed step says when its last command got no usable answer, so a device
// SLA can tell a lost device from a step that failed on a live one.
func TestFailedStepSaysWhenTheServerGaveNoAnswer(t *testing.T) {
	notFound := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"value":{"error":"no such element","message":"none"}}`))
	}
	unknown := func(message string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"value":{"error":"unknown error","message":"` + message + `"}}`))
		}
	}
	hang := func(_ http.ResponseWriter, r *http.Request) {
		// The server sees the client leave only once the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}
	for name, test := range map[string]struct {
		handler http.HandlerFunc
		down    bool
		want    bool
		// answered says that the device itself is known to have answered.
		answered bool
	}{
		"no element":         {handler: func(w http.ResponseWriter, _ *http.Request) { notFound(w) }, answered: true},
		"command failed":     {handler: unknown("the 'rm' shell command exited with code 1")},
		"server down":        {handler: hang, down: true, want: true},
		"server hung":        {handler: hang, want: true},
		"empty gateway page": {handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }, want: true},
		"HTML gateway page": {handler: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<html>"))
		}, want: true},
		"JSON gateway page": {handler: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"message":"no upstream"}`))
		}, want: true},
		"device unreachable": {handler: unknown("Could not proxy command to the remote server. Original error: connect ECONNREFUSED 127.0.0.1:8100"), want: true},
		"device gone":        {handler: unknown("adb: device 'emulator-5554' not found"), want: true},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(test.handler)
			defer server.Close()
			driver, err := newWebDriver(server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			if test.down {
				server.Close()
			}
			device := &Appium{driver: driver, session: "s1", elementTimeout: time.Second}
			result, err := device.Execute(context.Background(), &protocol.Action{Type: "appium_wait", Target: "Done", Params: map[string]any{"timeout_ms": 400}})
			if err != nil || result.Success {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			step, _ := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any)
			if got := step[protocol.DeviceStepNoAnswerKey] == true; got != test.want {
				t.Fatalf("no answer = %v, want %v (%s)", got, test.want, result.ErrorMessage)
			}
			if got := step[protocol.DeviceStepAnsweredKey] == true; got != test.answered {
				t.Fatalf("answered = %v, want %v (%s)", got, test.answered, result.ErrorMessage)
			}
		})
	}
}

// A wait that cuts its only lookup short says nothing about the server, so
// the step asks: one that answers its status was slow, not lost.
func TestCutOffLookupAsksTheServerWhetherItIsThere(t *testing.T) {
	for name, statusHangs := range map[string]bool{"slow screen": false, "hung server": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if r.URL.Path == "/status" && !statusHangs {
					_, _ = w.Write([]byte(`{"value":{"ready":true}}`))
					return
				}
				<-r.Context().Done()
			}))
			defer server.Close()
			driver, err := newWebDriver(server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			device := &Appium{driver: driver, session: "s1", elementTimeout: time.Second}
			started := time.Now()
			result, err := device.Execute(context.Background(), &protocol.Action{Type: "appium_wait", Target: "Done", Params: map[string]any{"timeout_ms": 300}})
			if err != nil || result.Success {
				t.Fatalf("result=%+v err=%v", result, err)
			}
			step, _ := result.ProtocolEvidence[DeviceStepEvidence].(map[string]any)
			if got := step[protocol.DeviceStepNoAnswerKey] == true; got != statusHangs {
				t.Fatalf("no answer = %v, want %v", got, statusHangs)
			}
			if step[protocol.DeviceStepAnsweredKey] != nil {
				t.Fatal("the server's status passes for the device's answer")
			}
			if took := time.Since(started); result.Duration > 3*time.Second || result.Duration+result.ExcludedTime < took-time.Second {
				t.Fatalf("the question is in the step's time, or in neither: duration %s, excluded %s, took %s", result.Duration, result.ExcludedTime, took)
			}
		})
	}
}

func TestNoAnswerIsJudgedByHowLongTheServerWasSilent(t *testing.T) {
	now := time.Now()
	ago := func(seconds int) time.Time { return now.Add(-time.Duration(seconds) * time.Second) }
	type exchange struct {
		sent     time.Time
		answered bool
		err      error
	}
	cutOff := func(seconds int) exchange { return exchange{sent: ago(seconds), err: context.DeadlineExceeded} }
	fine := exchange{sent: ago(80), answered: true}
	for name, test := range map[string]struct {
		before, during []exchange
		start          time.Time
		noAnswer       bool
		unsure         bool
	}{
		"nothing sent":            {before: []exchange{cutOff(90)}, start: ago(80)},
		"slow last lookup":        {during: []exchange{fine, cutOff(3)}, start: ago(80), unsure: true},
		"hung command":            {during: []exchange{fine, cutOff(12)}, start: ago(80), noAnswer: true},
		"hung before the restore": {during: []exchange{fine, cutOff(75), cutOff(10), cutOff(5)}, start: ago(80), noAnswer: true},
		"restore answered":        {during: []exchange{fine, cutOff(75), {sent: ago(1), answered: true}}, start: ago(80)},
		"silence between steps":   {before: []exchange{cutOff(60)}, during: []exchange{cutOff(4)}, start: ago(5), unsure: true},
		"refused by the element":  {during: []exchange{{sent: ago(2), answered: true, err: &webdriverError{status: 404, code: "no such element"}}}, start: ago(5)},
		"connection refused":      {during: []exchange{fine, {sent: ago(1), err: io.ErrUnexpectedEOF}}, start: ago(80), noAnswer: true},
		"canceled after a hang":   {during: []exchange{fine, cutOff(12), {sent: ago(1), err: context.Canceled}}, start: ago(80), noAnswer: true},
	} {
		t.Run(name, func(t *testing.T) {
			var log exchangeLog
			for _, e := range test.before {
				log.note(e.sent, e.answered, e.err)
			}
			before := log.snapshot()
			for _, e := range test.during {
				log.note(e.sent, e.answered, e.err)
			}
			noAnswer, unsure := log.noAnswerSince(before, test.start, hungCommandWait)
			if noAnswer != test.noAnswer || unsure != test.unsure {
				t.Fatalf("no answer = %v, unsure = %v; want %v, %v", noAnswer, unsure, test.noAnswer, test.unsure)
			}
		})
	}
}

// A ready settle reports its last look: an error from an earlier one, long
// since answered, is not why the screen was not ready.
func TestReadySettleForgetsAnErrorTheServerRecoveredFrom(t *testing.T) {
	var looks atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if looks.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"value":{"error":"stale element reference","message":"the screen is being redrawn"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"value":{"error":"no such element","message":"none"}}`))
	}))
	defer server.Close()
	driver, err := newWebDriver(server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	device := &Appium{driver: driver, session: "s1"}
	wait := time.Second
	_, err = device.settleReady(context.Background(), &protocol.Action{Type: "appium_tap", Params: map[string]any{"ready": "Home"}}, time.Now().Add(wait), wait, stepTiming{answered: time.Now()})
	if err == nil || looks.Load() < 2 || !strings.Contains(err.Error(), "no element matched") {
		t.Fatalf("after %d looks: %v", looks.Load(), err)
	}
}

// Only an answer that must be the device's own counts as one; any other error may be
// the server's.
func TestDeviceAnswered(t *testing.T) {
	refused := func(code string) error { return &webdriverError{status: 400, code: code} }
	for name, test := range map[string]struct {
		path string
		err  error
		want bool
	}{
		"a command carried out": {"/session/s1/element", nil, true},
		"the server's status":   {"/status", nil, false},
		"the server's settings": {"/session/s1/appium/settings", nil, false},
		"no such element":       {"/session/s1/element", refused("no such element"), true},
		"a stale element":       {"/session/s1/element/e1/click", refused("stale element reference"), true},
		"an element not ready":  {"/session/s1/element/e1/value", refused("invalid element state"), true},
		"an unknown error":      {"/session/s1/element", refused("unknown error"), false},
		"a bad argument":        {"/session/s1/element", refused("invalid argument"), false},
		"a session that ended":  {"/session/s1/element", refused("invalid session id"), false},
		"no answer in time":     {"/session/s1/element", context.DeadlineExceeded, false},
	} {
		if got := deviceAnswered(test.path, test.err); got != test.want {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}
