package api

import (
	"encoding/json"
	"testing"
	"time"
)

// With scale-out on, a fan-out subscription lost and restored inside the
// grace window keeps the sockets open, so events published in the gap are
// gone. The restore sends a resync message on every live-update socket
// (debugger streams excluded). With scale-out off a loss closes the
// fan-out-backed sockets as before and no new message is sent.
func TestFanoutGapSendsResyncOnlyWithScaleOut(t *testing.T) {
	type clients struct{ project, test, debug *Client }
	setup := func(t *testing.T, scaleOut bool) (*Server, clients) {
		t.Helper()
		hub := NewHub()
		go hub.Run()
		t.Cleanup(hub.Stop)
		c := clients{
			project: &Client{hub: hub, send: make(chan hubBroadcast, 4), projectID: "project-1"},
			test:    &Client{hub: hub, send: make(chan hubBroadcast, 4), testID: "test-1"},
			debug:   &Client{hub: hub, send: make(chan hubBroadcast, 4), debugSessionID: "debug-1"},
		}
		for _, client := range []*Client{c.project, c.test, c.debug} {
			hub.register <- client
		}
		waitForHubClientCount(t, hub, 3)
		return &Server{hub: hub, scaleOutEnabled: scaleOut, fanoutLossGrace: time.Hour}, c
	}
	expectResync := func(t *testing.T, name string, client *Client) {
		t.Helper()
		select {
		case msg := <-client.send:
			var payload map[string]any
			if err := json.Unmarshal(msg.payload, &payload); err != nil || payload["type"] != "resync" || payload["reason"] != "fanout_gap" {
				t.Fatalf("%s client got %s, want a fanout_gap resync", name, msg.payload)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s client got no resync after the fan-out gap", name)
		}
	}
	// expectNothing waits long enough for the hub's run loop to have
	// delivered a queued broadcast (and for a 250 ms resync retry to fire).
	expectNothing := func(t *testing.T, name string, client *Client) {
		t.Helper()
		select {
		case msg := <-client.send:
			t.Fatalf("%s client got %s, want no message", name, msg.payload)
		case <-time.After(400 * time.Millisecond):
		}
	}

	t.Run("scale-out on: gap inside the grace window resyncs once", func(t *testing.T) {
		srv, c := setup(t, true)
		srv.setFanoutSubscribed(true)
		expectNothing(t, "project (first subscribe)", c.project)
		srv.noteFanoutSubscriptionLost()
		srv.noteFanoutSubscriptionLost() // a second loss in the same gap
		srv.setFanoutSubscribed(true)
		expectResync(t, "project", c.project)
		expectResync(t, "test", c.test)
		expectNothing(t, "debug", c.debug)
		expectNothing(t, "project (second message)", c.project)
		// A steady resubscription without a loss sends nothing.
		srv.setFanoutSubscribed(true)
		expectNothing(t, "project (no gap)", c.project)
	})

	t.Run("scale-out on: gap past the grace window resyncs on restore", func(t *testing.T) {
		srv, c := setup(t, true)
		srv.fanoutLossGrace = 10 * time.Millisecond
		srv.setFanoutSubscribed(true)
		srv.noteFanoutSubscriptionLost()
		deadline := time.Now().Add(2 * time.Second)
		for srv.fanoutSubscribed.Load() && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if srv.fanoutSubscribed.Load() {
			t.Fatal("fixture: the grace timer never applied the loss")
		}
		srv.noteFanoutSubscriptionLost() // failed resubscribe attempt while down
		srv.setFanoutSubscribed(true)
		expectResync(t, "project", c.project)
	})

	t.Run("scale-out on: a full hub queue is retried, not dropped", func(t *testing.T) {
		hub := NewHub()
		t.Cleanup(hub.Stop)
		hub.broadcast = make(chan hubBroadcast, 1)
		hub.broadcast <- newHubBroadcast([]byte(`{"type":"filler"}`))
		srv := &Server{hub: hub, scaleOutEnabled: true, fanoutLossGrace: time.Hour}
		srv.setFanoutSubscribed(true)
		srv.noteFanoutSubscriptionLost()
		srv.setFanoutSubscribed(true)
		srv.fanoutLossMu.Lock()
		pending := srv.fanoutResyncPending
		srv.fanoutLossMu.Unlock()
		if !pending {
			t.Fatal("the resync was marked delivered although the hub queue refused it")
		}
		<-hub.broadcast // the queue drains
		select {
		case msg := <-hub.broadcast:
			var payload map[string]any
			if err := json.Unmarshal(msg.payload, &payload); err != nil || payload["type"] != "resync" {
				t.Fatalf("queued %s, want the resync", msg.payload)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the refused resync was never retried")
		}
		srv.fanoutLossMu.Lock()
		pending = srv.fanoutResyncPending
		srv.fanoutLossMu.Unlock()
		if pending {
			t.Fatal("the resync is still pending after delivery")
		}
	})

	t.Run("scale-out off: no resync message", func(t *testing.T) {
		srv, c := setup(t, false)
		srv.setFanoutSubscribed(true)
		srv.noteFanoutSubscriptionLost()
		srv.setFanoutSubscribed(true)
		expectNothing(t, "project", c.project)
		expectNothing(t, "test", c.test)
	})
}
