package engine

import (
	"errors"
	"log/slog"
	"runtime/debug"
	"strings"

	"github.com/jasonczech/apexload/pkg/dsl"
	"github.com/jasonczech/apexload/pkg/internal/boundedtext"
	"github.com/jasonczech/apexload/pkg/protocol"
)

// The process log leaves the run's page, so what it says of a device script's
// failed step or session is APEX's own reason (DeviceRowReason). The debugger
// has a log handler of its own and keeps the full error, and every other
// protocol's lines are as they were.
//
// Only what the device adapter gave can hold the driver's words: a result's
// error, an error it returned (deviceAdapterError) and a panic in it
// (devicePanicError). Both types are set where the engine calls the adapter.
// Any other error is the engine's own and is logged as it is: nothing else in
// the run may record it.

func deviceScript(script *dsl.Script) bool {
	return script != nil && strings.EqualFold(strings.TrimSpace(script.Protocol), "appium")
}

// deviceAdapter reports a protocol instance that is the device observer: only
// that collects device videos.
func deviceAdapter(p any) bool {
	_, ok := p.(protocol.DeviceVideoCollector)
	return ok
}

// deviceAdapterError is an error that the device adapter returned. It reads as
// the error it holds.
type deviceAdapterError struct{ error }

func (e deviceAdapterError) Unwrap() error { return e.error }

// fromAdapter marks err as the device adapter's when device is set.
func fromAdapter(device bool, err error) error {
	if err == nil || !device {
		return err
	}
	return deviceAdapterError{err}
}

// devicePanicError is a panic in the device adapter. It reads as the error it
// holds; logged is what the process log says of it, without the panic's value.
type devicePanicError struct {
	error
	logged string
}

func (e devicePanicError) Unwrap() error { return e.error }

// fromAdapterPanic marks err as a panic in the device adapter when device is
// set. It is called where the panic is recovered, for the stack.
func fromAdapterPanic(device bool, doing string, err error) error {
	if !device {
		return err
	}
	return devicePanicError{error: err, logged: doing + " panicked; " + devicePanicValue + "\n" + recoveredStack()}
}

// devicePanicValue stands for the value of a panic in the device adapter.
const devicePanicValue = "the panic's own text is left out, as it can name the device"

func recoveredStack() string {
	return boundedtext.TruncateUTF8(string(debug.Stack()), maxRecoveredStackLogBytes)
}

// devicePanicLogAttrs are the log attributes of a recovered panic in the
// device adapter.
func devicePanicLogAttrs(attrs ...any) []any {
	return append(attrs, "panic", devicePanicValue, "stack", recoveredStack())
}

// adapterLogError is the logged error of a call of the device adapter: word
// words what the adapter returned.
func adapterLogError(err error, word func(said string) string) error {
	var panicked devicePanicError
	if errors.As(err, &panicked) {
		return errors.New(panicked.logged)
	}
	var returned deviceAdapterError
	if errors.As(err, &returned) {
		return errors.New(word(err.Error()))
	}
	return err
}

// logsDeviceReasons reports a VUser of a device script whose lines go to the
// process log.
func (vu *VUser) logsDeviceReasons() bool {
	return vu != nil && vu.logHandler == nil && deviceScript(vu.Script)
}

// deviceStepLogText is the logged error of a failed device step.
func deviceStepLogText(said string) string {
	reason, _ := DeviceRowReason(DeviceErrorRow{ErrorMessage: said, DependencyType: "appium"})
	return reason
}

// stepLogError is the logged error of a step that has no result.
func (vu *VUser) stepLogError(err error) error {
	if vu.logsDeviceReasons() {
		err = adapterLogError(err, deviceStepLogText)
	}
	return scrubSensitiveError(err, vu.RedactionConfig)
}

// stepLogText is the logged error text of a row.
func (vu *VUser) stepLogText(said string) string {
	if vu.logsDeviceReasons() {
		return deviceStepLogText(said)
	}
	return said
}

// failedActionLogAttrs is actionLogAttrs of a failed step.
func (vu *VUser) failedActionLogAttrs(actionName string, resolved *protocol.Action, result *protocol.Result, cfg dsl.LogConfig, redaction *RedactionConfig) []any {
	attrs := actionLogAttrs(actionName, resolved, result, cfg, true, redaction)
	if result == nil || !vu.logsDeviceReasons() {
		return attrs
	}
	for i := 0; i+1 < len(attrs); i += 2 {
		if attrs[i] == "error" {
			attrs[i+1] = deviceStepLogText(result.ErrorMessage)
		}
	}
	return attrs
}

// protocolInitLogError is the logged error of a protocol that did not start:
// for a device script, a session that did not open. handler is the debugger's,
// when it has one.
func protocolInitLogError(script *dsl.Script, handler slog.Handler, err error) error {
	if handler != nil || !deviceScript(script) {
		return err
	}
	return adapterLogError(err, func(said string) string { return DeviceNotOpened + DeviceSessionReason(said) })
}

// deviceNotInitialized is the adapter's own answer to a health check before
// its session is asked for.
const deviceNotInitialized = "appium is not initialized"

// protocolHealthLogError is the logged error of a failed health check.
func protocolHealthLogError(err error) error {
	return adapterLogError(err, func(said string) string {
		if said == deviceNotInitialized {
			return said
		}
		if reason := DeviceServerReason(said); reason != "" {
			return reason
		}
		return "the Appium server could not be checked"
	})
}

// protocolTeardownLogError is the logged error of a protocol that did not
// close cleanly.
func protocolTeardownLogError(err error) error {
	return adapterLogError(err, func(said string) string {
		const unclean = "the device session did not close cleanly"
		if reason := DeviceServerReason(said); reason != "" {
			return unclean + ": " + reason
		}
		return unclean
	})
}
