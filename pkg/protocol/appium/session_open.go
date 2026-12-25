package appium

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/jasonczech/apexload/pkg/deviceprovider"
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
	a.settleLate(func() {
		if late := <-answers; late.err == nil {
			driver.deleteLateSession(background, late.id)
		}
	})
	return "", nil, sessionNotAwaited(ctx.Err())
}

// settleLate runs what gets rid of a session nobody uses in the background;
// awaitLateSessions waits for it. The channel closes when it is done.
func (a *Appium) settleLate(settle func()) <-chan struct{} {
	a.forgetSettled()
	done := make(chan struct{})
	a.lateSessions = append(a.lateSessions, done)
	go func() {
		defer close(done)
		settle()
	}()
	return done
}

func (a *Appium) forgetSettled() {
	a.lateSessions = slices.DeleteFunc(a.lateSessions, func(done chan struct{}) bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
}

// afterLateSessions gives back what a session of the virtual user that is not
// settled yet can still use, once none is left.
func (a *Appium) afterLateSessions(giveBack func()) {
	a.forgetSettled()
	pending := slices.Clone(a.lateSessions)
	if len(pending) == 0 {
		giveBack()
		return
	}
	go func() {
		for _, done := range pending {
			<-done
		}
		giveBack()
	}()
}

// claimDevice hides the device a session got in the errors that follow, by
// what the server itself calls it, and takes it for a virtual user of a
// device list, whose whole group then hides its udid. A session
// on a device that another virtual user of the group has is deleted and
// refused. A virtual user keeps its device while it renews a lost session:
// its session may be lost because this one took the device. Only when both
// renew a lost session can they trade devices. The first emulator of every host
// has one serial, so behind a generic URL, which may be a grid, that serial
// is no claim.
func (a *Appium) claimDevice(ctx context.Context, session string, capabilities map[string]any) error {
	reported := deviceprovider.ReportedUDIDs(capabilities)
	a.driver.hidden = a.driver.hidden.withUDIDs(reported)
	if !deviceprovider.IsCloud(a.provider.Name()) {
		for _, device := range deviceprovider.NamedDevice(capabilities) {
			a.driver.hidden = a.driver.hidden.withName(device.Name)
		}
	}
	a.driver.group.Hide(reported...)
	if a.device.Index == 0 {
		return nil
	}
	udid := deviceprovider.ReportedUDID(capabilities)
	if a.provider.Name() != deviceprovider.Local && deviceprovider.IsEmulatorSerial(udid) {
		udid = ""
	}
	holder, ok := a.openDevices.Claim(a.device.Index, udid)
	if ok {
		return nil
	}
	driver, background := a.driver.apart(), context.WithoutCancel(ctx)
	a.settleLate(func() { driver.deleteLateSession(background, session) })
	return fmt.Errorf("the server opened the device that device %d of the device list already runs on (%s), so the session was closed: give each entry the udid of its own device", holder, deviceprovider.DeviceTag(udid))
}

// sessionNotAwaitedError is the end of a wait for a session that the server
// never answered: no error of the connection to it is one.
type sessionNotAwaitedError struct{ err error }

func (e sessionNotAwaitedError) Error() string {
	return fmt.Sprintf("appium %s /session: %v", http.MethodPost, e.err)
}

func (e sessionNotAwaitedError) Unwrap() error { return e.err }

func sessionNotAwaited(err error) error { return sessionNotAwaitedError{err: err} }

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

// awakeInterval is the longest gap between two reads that keep a session
// alive before its first step.
const awakeInterval = time.Minute

// keepAwake keeps the session of an iPad alive until its virtual user's first
// step: the engine opens it before the load starts, and it then waits out its
// group's start offset and ramp, while Appium ends a session that gets no
// command for appium:newCommandTimeout. It reads the session's settings, which
// changes nothing, until endAwake. Only for iOS on the script's own server:
// Android and device cloud sessions are left as they were.
func (a *Appium) keepAwake() {
	if a.endAwake != nil {
		a.endAwake()
	}
	a.endAwake = func() {}
	if !a.ownIOS || a.session == "" {
		return
	}
	seconds, ok := deviceprovider.CapabilityNumber(a.capabilities, "newCommandTimeout")
	if !ok {
		seconds = 60 // Appium's own
	}
	if seconds <= 0 {
		return // never ends
	}
	every := awakeInterval
	if seconds < 3*awakeInterval.Seconds() {
		every = max(time.Duration(seconds*float64(time.Second))/3, time.Millisecond)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	driver, path := a.driver.apart(), "/session/"+url.PathEscape(a.session)+"/appium/settings"
	go func() {
		defer close(done)
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			readCtx, stop := context.WithTimeout(ctx, hubProbeTimeout)
			var settings map[string]any
			err := driver.call(readCtx, http.MethodGet, path, nil, &settings)
			stop()
			if isSessionGone(err) {
				return
			}
		}
	}()
	// Safe to call again, and from a teardown beside a step.
	a.endAwake = func() {
		cancel()
		<-done
	}
}
