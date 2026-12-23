package appium

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"
)

const (
	// lateSessionGrace is how much longer than the session timeout a request
	// nobody waits for any more may take: a hub that queued it answers late.
	lateSessionGrace = 30 * time.Second
	// lateDeleteTries is how often a session that opened too late is asked
	// to be deleted, lateDeleteWait apart.
	lateDeleteTries = 3
	lateDeleteWait  = time.Second
)

type openedSession struct {
	id           string
	capabilities map[string]any
	err          error
}

// requestSession asks the server for a session and waits until ctx ends or
// the session timeout passes. Hanging up would not stop the server: it would
// finish the session with no owner, and the device would stay busy. So a
// request given up on runs on in the background, and the session it brings
// is deleted; RenewSession and Teardown wait for that (awaitLateSessions).
func (a *Appium) requestSession(ctx context.Context) (string, map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, a.sessionTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", nil, sessionNotAwaited(err)
	}
	driver, capabilities := a.driver.apart(), a.capabilities
	background := context.WithoutCancel(ctx)
	requestCtx, stopRequest := context.WithTimeout(background, a.sessionTimeout+lateSessionGrace)
	answers := make(chan openedSession, 1)
	go func() {
		defer stopRequest()
		id, returned, err := driver.newSession(requestCtx, capabilities)
		answers <- openedSession{id: id, capabilities: returned, err: err}
	}()
	select {
	case opened := <-answers:
		return opened.id, opened.capabilities, opened.err
	case <-ctx.Done():
	}
	a.lateSessions = slices.DeleteFunc(a.lateSessions, func(done chan struct{}) bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	done := make(chan struct{})
	a.lateSessions = append(a.lateSessions, done)
	go func() {
		defer close(done)
		if late := <-answers; late.err == nil {
			driver.deleteLateSession(background, late.id)
		}
	}()
	return "", nil, sessionNotAwaited(ctx.Err())
}

func sessionNotAwaited(err error) error {
	return fmt.Errorf("appium %s /session: %w", http.MethodPost, err)
}

func (d *webdriver) deleteLateSession(ctx context.Context, session string) {
	for try := range lateDeleteTries {
		if try > 0 {
			time.Sleep(lateDeleteWait)
		}
		deleteCtx, cancel := context.WithTimeout(ctx, abandonedDeleteTimeout)
		err := d.deleteSession(deleteCtx, session)
		cancel()
		if err == nil || isUnknownSession(err) {
			return
		}
	}
}

// awaitLateSessions waits, within ctx, until no session request that was
// given up on can still leave a session behind.
func (a *Appium) awaitLateSessions(ctx context.Context) {
	for _, done := range a.lateSessions {
		select {
		case <-done:
		case <-ctx.Done():
			return
		}
	}
	a.lateSessions = nil
}
