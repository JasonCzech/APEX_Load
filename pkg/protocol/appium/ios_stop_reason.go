package appium

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Why an iOS app stopped. The app's state shows that it did (app_state.go);
// iOS logs why, within a second, in an entry of SpringBoard's. On the
// script's own Appium server that log is read, but only once a stop was
// found and at most twice, or once for a frozen app whose close is in doubt
// (ios_close.go): each read moves up to several hundred kilobytes of the
// whole device's log to the generator. Only a fixed sentence leaves this file,
// never a line, a pid or a time.
const (
	// maxStopReasonReads bounds the reads of the log for one stop, and
	// stopReasonPause is the time between two: the entry can come after the
	// state that shows the stop.
	maxStopReasonReads = 2
	stopReasonPause    = time.Second
	// frontAnswerLag is how long before a question that was answered "in
	// front" the app may have stopped all the same: iOS answers so for a
	// moment after a crash.
	frontAnswerLag = time.Second
	// hostClockStep is how far the time in an HTTP answer's Date header can
	// be behind the clock it was taken from: it has whole seconds.
	hostClockStep = time.Second
	// maxEntryLead is how far the newest entry can be ahead of the Date header
	// of its own answer when both come from one clock.
	maxEntryLead = 2 * time.Second

	iosLogType = "syslog"
	// maxExitWord bounds a name iOS gives an exit's domain or code.
	maxExitWord = 32
)

// What a stop's text says when the log named no reason.
const (
	stopNotAsked  = "iOS does not say why"
	stopNotLogged = "the device's log does not say why"
	stopLogCut    = "the device's log did not reach back far enough to say why"
	stopLogEmpty  = "the device's log has nothing from that time, so the reason is not known"
	stopLogUnread = "the device's log could not be read, so the reason is not known"
	// mayHaveLeft follows the reason of an end that iOS chose, after a step that
	// was not followed to its screen: nothing showed the app leaving the front.
	mayHaveLeft        = "; it was not seen to leave the front, but may have"
	stopInUnknownWords = "iOS logged that the app ended, in a form APEX Load does not know yet"
)

// readsStopReason reports a session whose device log is read for the reason
// of a stop: XCUITest on the script's own Appium server.
func (a *Appium) readsStopReason() bool { return a.ownIOS && a.xcuitest() }

// addStopReason puts what iOS logged about a stop just found into its text.
// The stop counts whatever the log says, and also when it cannot be read.
func (a *Appium) addStopReason(ctx context.Context, event *crashEvent) {
	if a.readsStopReason() && !event.reasoned {
		exit := a.stopReason(ctx, event.app, a.expectedApp().aliveFrom)
		event.note, event.closed, event.reasoned = exit.reason, exit.fromOutside, true
		if event.unsure && exit.byMemory {
			event.note += mayHaveLeft
		}
	}
}

// stopReason looks for the exit of an app that was still running at
// aliveFrom: an older one is not this stop. One closed from outside is
// believed only after the second read: the script's own close just before a
// start can be logged late, and the crash after it later still. An exit that
// a read for another app showed is taken as read. Unless it was a crash, the
// log is read all the same, and twice if the first read shows no later exit:
// the app may have run again and crashed since. A stop
// whose log could not be read has only a reason.
func (a *Appium) stopReason(ctx context.Context, app string, aliveFrom time.Time) appExit {
	last := a.takeExit(app, aliveFrom)
	if last.crashed {
		return last
	}
	// The reads below keep it too.
	defer a.takeExit(app, aliveFrom)
	kept := last.reason != ""
	unread, empty, cut := false, true, false
	for read := range maxStopReasonReads {
		if read > 0 && pause(ctx, stopReasonPause) != nil {
			unread = true
			break
		}
		log, err := a.readHostLog(ctx)
		readable := err == nil && log.oneClock()
		if readable {
			if exit := log.lastExit(app, aliveFrom); exit.reason != "" {
				last, kept = exit, false
			}
		}
		if last.reason != "" && !last.fromOutside && !kept {
			return last
		}
		if !readable {
			unread = true
			continue
		}
		// The newest entry is the last. A log that ended before the stop says
		// nothing about it.
		if n := len(log.entries); n > 0 && log.latest(log.entries[n-1]).After(aliveFrom) {
			empty = false
			cut = cut || read == 0 && n >= serverLogBufferEntries && log.earliest(log.entries[0]).After(aliveFrom)
		}
	}
	switch {
	case last.reason != "":
		return last
	case unread:
		return appExit{reason: stopLogUnread}
	case empty:
		return appExit{reason: stopLogEmpty}
	case cut:
		return appExit{reason: stopLogCut}
	}
	return appExit{reason: stopNotLogged}
}

// readHostLog reads what the device logged since the last read, without the
// end of a frozen app that the script closed (ios_close.go). The error may
// quote a line, so it goes nowhere.
func (a *Appium) readHostLog(ctx context.Context) (hostLog, error) {
	readCtx, cancel := context.WithTimeout(ctx, crashLogReadTimeout)
	defer cancel()
	var log hostLog
	err := a.driver.call(readCtx, http.MethodPost, "/session/"+url.PathEscape(a.session)+logPaths[0], map[string]string{"type": iosLogType}, &log)
	a.takeOwnExit(log.entries)
	if err == nil {
		// Each entry is read once, whichever app the read is for.
		a.noteExits(log)
	}
	return log, err
}

// hostLog is a log read with the server's clock beside the generator's: the
// server stamps each entry with its own.
type hostLog struct {
	entries []logEntry
	// hostTime is the time in the answer's Date header (zero: none), and
	// answered when that header came back.
	hostTime, answered time.Time
}

// noteHostTime reads the clock of the server that answered.
func (l *hostLog) noteHostTime(header http.Header) {
	l.answered = time.Now()
	if at, err := http.ParseTime(header.Get("Date")); err == nil {
		l.hostTime = at
	}
}

// oneClock reports a header taken from the clock that stamped the entries, as
// far as they show it: no entry is later than the answer that holds it. A
// proxy can write a header of its own.
func (l hostLog) oneClock() bool {
	n := len(l.entries)
	return !l.hostTime.IsZero() && (n == 0 || l.entries[n-1].at().Sub(l.hostTime) <= maxEntryLead)
}

// latest and earliest are when an entry was logged, on the generator's
// clock: the header leaves a second open between them.
func (l hostLog) latest(entry logEntry) time.Time {
	return l.answered.Add(entry.at().Sub(l.hostTime))
}

func (l hostLog) earliest(entry logEntry) time.Time { return l.latest(entry).Add(-hostClockStep) }

// lastExit is the app's last exit after aliveFrom, without a reason when
// there is none. An app closed from outside must surely have ended after
// it: the script may have closed the app itself just before.
func (l hostLog) lastExit(app string, aliveFrom time.Time) appExit {
	for i := len(l.entries) - 1; i >= 0; i-- {
		exit, found := parseAppExit(l.entries[i].Message, app)
		if !found {
			continue
		}
		at := l.latest(l.entries[i])
		if exit.fromOutside {
			at = l.earliest(l.entries[i])
		}
		if at.After(aliveFrom) {
			exit.at = at
			return exit
		}
	}
	return appExit{}
}

// appExit is what an entry says about the end of an app. fromOutside:
// something else closed it. crashed: a signal of a crash ended it. byMemory:
// iOS ended it to free memory, or killed it. at is when, on the generator's
// clock (zero: the log named no exit).
type appExit struct {
	reason                         string
	fromOutside, crashed, byMemory bool
	at                             time.Time
}

const exitWords = "Process exited: "

// exitStatus is the domain and code of an exit: "domain:signal(2)
// code:SIGTRAP(5)", "code:0" or "code:force-quit(0xfbfbfbfb)".
var exitStatus = regexp.MustCompile(`\bdomain:([A-Za-z][^\s()<>]*)\((\d{1,10})\) code:(?:([A-Za-z][^\s()<>]*)\()?(0x[0-9A-Fa-f]{1,8}|\d{1,10})\)?(?:[\s>,;]|$)`)

// Domains and codes seen in the lab, by number.
const (
	exitDomainJetsam       = "1"
	exitDomainSignal       = "2"
	exitDomainFrontBoard   = "10"
	exitDomainRunningBoard = "15"
	exitCodeForceQuit      = 0xfbfbfbfb
)

// parseAppExit reads an entry that says that the app's process ended. It
// names the app as app<BUNDLE> or app<BUNDLE(…)>, before or after the words.
func parseAppExit(message, app string) (appExit, bool) {
	_, said, found := strings.Cut(message, exitWords)
	if !found || !namesApp(message, app) {
		return appExit{}, false
	}
	if strings.Contains(said, "RBSProcessExitContext| voluntary") {
		return appExit{reason: "iOS says the app ended itself"}, true
	}
	unknown := appExit{reason: stopInUnknownWords}
	match := exitStatus.FindStringSubmatch(said)
	if match == nil {
		return unknown, true
	}
	domain, number, name, code := exitWord(match[1]), match[2], exitWord(match[3]), match[4]
	value, err := strconv.ParseUint(code, 0, 64)
	if err != nil || domain == "" {
		return unknown, true
	}
	switch {
	case number == exitDomainSignal && value == 5:
		return appExit{reason: "iOS says it crashed: SIGTRAP (its own code stopped on an error)", crashed: true}, true
	case number == exitDomainSignal && value == 6:
		return appExit{reason: "iOS says it crashed: SIGABRT (it gave up after an error)", crashed: true}, true
	case number == exitDomainSignal && value == 11:
		return appExit{reason: "iOS says it crashed: SIGSEGV (it used memory it may not use)", crashed: true}, true
	case number == exitDomainSignal:
		if name == "" {
			name = code
		}
		// SIGILL, SIGEMT, SIGFPE, SIGBUS and SIGSYS are crashes too; SIGKILL is
		// iOS ending the app.
		return appExit{reason: fmt.Sprintf("iOS says a signal ended it (%s)", name), crashed: slices.Contains([]uint64{4, 7, 8, 10, 12}, value), byMemory: value == 9}, true
	case number == exitDomainJetsam:
		return appExit{reason: "iOS says it ended the app to free memory", byMemory: true}, true
	case number == exitDomainRunningBoard && value == 0:
		return appExit{reason: "iOS says it was closed on request; no step of this script did that", fromOutside: true}, true
	case number == exitDomainFrontBoard && value == exitCodeForceQuit:
		return appExit{reason: "iOS says it was force-quit; no step of this script did that", fromOutside: true}, true
	}
	if name != "" {
		code = name + "(" + code + ")"
	}
	return appExit{reason: fmt.Sprintf("iOS gives a reason APEX Load does not know yet: %s(%s), %s", domain, number, code)}, true
}

// namesApp reports an entry about this app: not one whose bundle id only
// starts with it, as a widget's does, nor one that names it inside another
// process (insideIdentity).
func namesApp(message, app string) bool {
	name := "app<" + app
	for from := 0; ; {
		at := strings.Index(message[from:], name)
		if at < 0 {
			return false
		}
		at += from
		from = at + len(name)
		if rest := message[from:]; (strings.HasPrefix(rest, ">") || strings.HasPrefix(rest, "(")) && !insideIdentity(message[:at]) {
			return true
		}
	}
}

// insideIdentity reports that before leaves a process's name open, as in
// "xpcservice<…([app<": iOS names a helper process of an app, such as its web
// view's, with the app inside, and its end is not the app's. A name is what
// has a "<" right after a word; the other "<" of an entry do not.
func insideIdentity(before string) bool {
	var open []bool
	for i := range len(before) {
		switch before[i] {
		case '<':
			named := i > 0 && (before[i-1]|0x20 >= 'a' && before[i-1]|0x20 <= 'z')
			open = append(open, named)
		case '>':
			// The ">" of an arrow closes nothing.
			if (i == 0 || before[i-1] != '-') && len(open) > 0 {
				open = open[:len(open)-1]
			}
		}
	}
	return slices.Contains(open, true)
}

// exitWord is a name of iOS's with nothing in it but letters, digits, "-"
// and "_".
func exitWord(name string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return -1
	}, name)
	return name[:min(len(name), maxExitWord)]
}
