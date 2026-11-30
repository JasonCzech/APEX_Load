package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jasonczech/apexload/pkg/storage"
)

func shutdownTestWebhook(url string) NotificationsSettings {
	return NotificationsSettings{Webhooks: []NotificationWebhookSettings{{
		Name: "ops", Enabled: true, URL: url, Format: notificationFormatSlack,
	}}}
}

func testAbortedShutdownEvent(testID string) NotificationEvent {
	return NotificationEvent{
		Type: notificationEventTestAborted, TestID: testID, TestName: "nightly", Status: "ABORTED",
		Conditions: []string{"aborted_by:" + testAbortOriginControllerShutdown}, Timestamp: time.Now(),
	}
}

// finalStatusRecorder collects each webhook's last observed status.
type finalStatusRecorder struct {
	mu       sync.Mutex
	statuses []string
}

func (r *finalStatusRecorder) observe(_ NotificationWebhookSettings, status string) {
	// Pending is reported at admission and dropped at refusal, both in the
	// dispatching goroutine; only a delivery goroutine reports these.
	if status != "delivered" && status != "failed" {
		return
	}
	r.mu.Lock()
	r.statuses = append(r.statuses, status)
	r.mu.Unlock()
}

func (r *finalStatusRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.statuses...)
}

// A controller shutdown sends test_aborted for the runs it stops moments
// before the dispatcher closes; a slow endpoint must still receive it.
func TestServerShutdownDeliversSlowTestAbortedNotification(t *testing.T) {
	t.Setenv(notificationsAllowInsecureHTTPEnv, "true")
	var received atomic.Int32
	var body atomic.Value
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body.Store(string(raw))
		time.Sleep(300 * time.Millisecond)
		received.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()

	store, err := storage.NewSQLiteStore(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	server := NewServer(ServerConfig{Store: store})
	server.runner.notifier.Close()
	server.runner.notifier = newNotificationDispatcher(receiver.Client())

	statuses := &finalStatusRecorder{}
	if !server.runner.notifier.DispatchObserved(shutdownTestWebhook(receiver.URL), testAbortedShutdownEvent("aborted-run"), statuses.observe) {
		t.Fatal("test_aborted delivery was not admitted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if got := received.Load(); got != 1 {
		t.Fatalf("receiver completed %d test_aborted requests before shutdown returned, want 1", got)
	}
	if got := statuses.snapshot(); len(got) != 1 || got[0] != "delivered" {
		t.Fatalf("delivery statuses = %v, want [delivered]", got)
	}
	if text, _ := body.Load().(string); !strings.Contains(text, "Test Aborted") {
		t.Fatalf("receiver body = %q, want the test_aborted payload", text)
	}
	if server.runner.notifier.Dispatch(shutdownTestWebhook(receiver.URL), testAbortedShutdownEvent("late-run")) {
		t.Fatal("dispatcher admitted a delivery after shutdown")
	}
}

// Shutdown waits for an admitted delivery's retries, not only its first
// attempt.
func TestNotificationShutdownDrainsAdmittedRetries(t *testing.T) {
	t.Setenv(notificationsAllowInsecureHTTPEnv, "true")
	var attempts atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer receiver.Close()
	dispatcher := newNotificationDispatcher(receiver.Client())
	statuses := &finalStatusRecorder{}
	if !dispatcher.DispatchObserved(shutdownTestWebhook(receiver.URL), testAbortedShutdownEvent("retry-run"), statuses.observe) {
		t.Fatal("delivery was not admitted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if cancelled := dispatcher.Shutdown(ctx); cancelled != 0 {
		t.Fatalf("Shutdown cancelled %d deliveries, want 0", cancelled)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("attempts = %d, want 2 (one retry)", got)
	}
	if got := statuses.snapshot(); len(got) != 1 || got[0] != "delivered" {
		t.Fatalf("delivery statuses = %v, want [delivered]", got)
	}
}

// A hung endpoint is cancelled at the drain deadline and Shutdown returns.
func TestNotificationShutdownCancelsHungDeliveryAtDeadline(t *testing.T) {
	t.Setenv(notificationsAllowInsecureHTTPEnv, "true")
	requestStarted := make(chan struct{}, 1)
	requestCancelled := make(chan struct{}, 1)
	release := make(chan struct{})
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The server notices a closed connection only once the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		requestStarted <- struct{}{}
		select {
		case <-r.Context().Done():
			requestCancelled <- struct{}{}
		case <-release:
		}
	}))
	defer receiver.Close()
	// Runs before receiver.Close, which waits for its handlers.
	defer close(release)
	dispatcher := newNotificationDispatcher(receiver.Client())
	statuses := &finalStatusRecorder{}
	if !dispatcher.DispatchObserved(shutdownTestWebhook(receiver.URL), testAbortedShutdownEvent("hung-run"), statuses.observe) {
		t.Fatal("delivery was not admitted")
	}
	select {
	case <-requestStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("delivery never reached the receiver")
	}

	// The drain leaves shutdownNotificationDrainReserve on the deadline, so a
	// deadline 300 ms beyond the reserve waits about 300 ms.
	ctx, cancel := context.WithTimeout(context.Background(), shutdownNotificationDrainReserve+300*time.Millisecond)
	defer cancel()
	started := time.Now()
	shutdownNotifications(ctx, dispatcher)
	elapsed := time.Since(started)
	if elapsed < 250*time.Millisecond || elapsed > shutdownNotificationDrainReserve {
		t.Fatalf("drain took %s, want about 300 ms (inside the deadline's reserve)", elapsed)
	}
	select {
	case <-requestCancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("hung request was not cancelled after the drain deadline")
	}
	deadline := time.Now().Add(5 * time.Second)
	for dispatcher.pending.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := dispatcher.pending.Load(); got != 0 {
		t.Fatalf("pending deliveries after cancellation = %d", got)
	}
	if got := statuses.snapshot(); len(got) != 1 || got[0] != "failed" {
		t.Fatalf("delivery statuses = %v, want [failed]", got)
	}
	if dispatcher.Dispatch(shutdownTestWebhook(receiver.URL), testAbortedShutdownEvent("late-run")) {
		t.Fatal("dispatcher admitted a delivery after shutdown")
	}
}

func TestNotificationShutdownReportsCancelledDeliveries(t *testing.T) {
	t.Setenv(notificationsAllowInsecureHTTPEnv, "true")
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer receiver.Close()
	defer close(release)
	dispatcher := newNotificationDispatcher(receiver.Client())
	settings := NotificationsSettings{Webhooks: []NotificationWebhookSettings{
		{Name: "a", Enabled: true, URL: receiver.URL + "/a", Format: notificationFormatSlack},
		{Name: "b", Enabled: true, URL: receiver.URL + "/b", Format: notificationFormatSlack},
	}}
	if !dispatcher.Dispatch(settings, testAbortedShutdownEvent("two-sinks")) {
		t.Fatal("deliveries were not admitted")
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("deliveries never reached the receiver")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if cancelled := dispatcher.Shutdown(ctx); cancelled != 2 {
		t.Fatalf("Shutdown reported %d cancelled deliveries, want 2", cancelled)
	}
	// Repeated and immediate closes are safe once shut down.
	dispatcher.Close()
	dispatcher.Close()
	if cancelled := (&notificationDispatcher{}).Shutdown(ctx); cancelled != 0 {
		t.Fatalf("zero dispatcher Shutdown = %d", cancelled)
	}
	var nilDispatcher *notificationDispatcher
	nilDispatcher.Close()
}

// Every delivery admitted while Shutdown begins is either finished before it
// returns or refused; none is admitted afterwards. Run with -race.
func TestNotificationShutdownRacesAdmissionWithoutLosingDeliveries(t *testing.T) {
	t.Setenv(notificationsAllowInsecureHTTPEnv, "true")
	var received atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		received.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	dispatcher := newNotificationDispatcher(receiver.Client())
	statuses := &finalStatusRecorder{}

	var admitted atomic.Int32
	var shutdownReturned atomic.Bool
	startDispatch := make(chan struct{})
	var dispatchers sync.WaitGroup
	for worker := range 8 {
		dispatchers.Add(1)
		go func() {
			defer dispatchers.Done()
			<-startDispatch
			for i := range 20 {
				settings := shutdownTestWebhook(receiver.URL + "/" + string(rune('a'+worker)) + string(rune('a'+i)))
				after := shutdownReturned.Load()
				if dispatcher.DispatchObserved(settings, testAbortedShutdownEvent("race"), statuses.observe) {
					if after {
						t.Error("dispatcher admitted a delivery after Shutdown returned")
					}
					admitted.Add(1)
				}
				time.Sleep(time.Millisecond)
			}
		}()
	}
	close(startDispatch)
	time.Sleep(15 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if cancelled := dispatcher.Shutdown(ctx); cancelled != 0 {
		t.Fatalf("Shutdown cancelled %d deliveries, want 0", cancelled)
	}
	shutdownReturned.Store(true)
	finishedAtShutdown := len(statuses.snapshot())
	dispatchers.Wait()
	if admitted.Load() == 0 {
		t.Fatal("no delivery was admitted before Shutdown")
	}
	if got := int32(finishedAtShutdown); got != admitted.Load() {
		t.Fatalf("finished deliveries when Shutdown returned = %d, admitted = %d", got, admitted.Load())
	}
	if got := received.Load(); got != admitted.Load() {
		t.Fatalf("receiver got %d deliveries, admitted %d", got, admitted.Load())
	}
	for _, status := range statuses.snapshot() {
		if status != "delivered" {
			t.Fatalf("delivery status %q, want delivered", status)
		}
	}
}
